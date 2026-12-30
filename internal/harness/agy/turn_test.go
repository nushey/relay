package agy

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/testkit"
)

type heldWrite struct {
	entered, release chan struct{}
	size             int
}

func (w heldWrite) MarshalJSON() ([]byte, error) {
	close(w.entered)
	<-w.release
	return json.Marshal(map[string]string{"method": "test/noise", "params": strings.Repeat("a", w.size)})
}

type startedContext struct {
	context.Context
	started *sync.WaitGroup
}

func (startedContext) Value(any) any { return nil }

func (c startedContext) AfterFunc(f func()) func() bool {
	c.started.Add(1)
	return context.AfterFunc(c.Context, func() {
		defer c.started.Done()
		f()
	})
}

func openGated(t *testing.T, mode string) (agy *agent, reached, proceed chan struct{}) {
	t.Helper()
	reached, proceed = make(chan struct{}), make(chan struct{})
	command := fakeCLI(mode)
	var once sync.Once
	agy, err := open(t.Context(), command, harness.Options{Host: harnesstest.Host{OnProgress: func(string) {
		once.Do(func() {
			close(reached)
			<-proceed
		})
	}}}, "chosen", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(agy.Close)
	return agy, reached, proceed
}

func cancelDuringHeldWrite(t *testing.T, agy *agent, reached, proceed chan struct{}, size int) (heldWrite, <-chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	callbacks := &sync.WaitGroup{}
	turn := make(chan error, 1)
	go func() {
		_, err := agy.Turn(startedContext{ctx, callbacks}, "first")
		turn <- err
	}()
	<-reached
	held := heldWrite{entered: make(chan struct{}), release: make(chan struct{}), size: size}
	go func() { _ = agy.Send(held) }()
	<-held.entered
	cancel()
	callbacks.Wait()
	close(proceed)
	return held, turn
}

func TestAgyCancelJoinsStartedCancellation(t *testing.T) {
	agy, reached, proceed := openGated(t, "late-cancel")
	held, turn := cancelDuringHeldWrite(t, agy, reached, proceed, 0)
	select {
	case err := <-turn:
		close(held.release)
		t.Fatalf("turn returned %v while its session/cancel was still being written", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(held.release)
	if err := <-turn; !errors.Is(err, context.Canceled) || !agy.Alive() {
		t.Fatalf("cancelled turn = %v, alive = %t", err, agy.Alive())
	}
	if _, err := agy.Turn(t.Context(), "second"); err != nil {
		t.Fatalf("next turn = %v", err)
	}
}

func TestAgyGraceReleasesBlockedCancellation(t *testing.T) {
	var agy *agent
	testkit.CancelWithChild(t, func(ctx context.Context) error {
		var reached, proceed chan struct{}
		agy, reached, proceed = openGated(t, "blocked-cancel")
		agy.grace = 200 * time.Millisecond
		turnCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		callbacks := &sync.WaitGroup{}
		turn := make(chan error, 1)
		go func() {
			_, err := agy.Turn(startedContext{turnCtx, callbacks}, "first")
			turn <- err
		}()
		<-reached
		held := heldWrite{entered: make(chan struct{}), release: make(chan struct{}), size: 4 << 20}
		go func() { _ = agy.Send(held) }()
		<-held.entered
		close(held.release)
		<-ctx.Done()
		callbacks.Wait()
		close(proceed)
		return <-turn
	})
	if agy.Alive() {
		t.Fatal("blocked process reported alive")
	}
}

func TestAgyCancel(t *testing.T) {
	start := func(t *testing.T, mode string) *agent {
		command := fakeCLI(mode)
		agy, err := open(t.Context(), command, harness.Options{}, "chosen", "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(agy.Close)
		return agy
	}
	t.Run("keeps the session", func(t *testing.T) {
		agy := start(t, "cancel")
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)
		if _, err := agy.Turn(ctx, "first"); !errors.Is(err, context.Canceled) || !agy.Alive() {
			t.Fatalf("cancelled turn = %v, alive = %t", err, agy.Alive())
		}
		if answer, err := agy.Turn(t.Context(), "second"); err != nil || answer != "hello world" {
			t.Fatalf("next turn = %q, %v", answer, err)
		}
	})
	t.Run("ends a stuck process", func(t *testing.T) {
		var agy *agent
		testkit.CancelWithChild(t, func(ctx context.Context) error {
			agy = start(t, "stuck")
			agy.grace = 200 * time.Millisecond
			_, err := agy.Turn(ctx, "first")
			return err
		})
		if agy.Alive() {
			t.Fatal("stuck process reported alive")
		}
	})
	t.Run("releases a blocked prompt", func(t *testing.T) {
		var agy *agent
		testkit.CancelWithChild(t, func(ctx context.Context) error {
			agy = start(t, "blocked")
			agy.grace = 200 * time.Millisecond
			_, err := agy.Turn(ctx, strings.Repeat("a", 4<<20))
			return err
		})
		if agy.Alive() {
			t.Fatal("blocked process reported alive")
		}
	})
}

func TestContextUsageFromSessionUpdates(t *testing.T) {
	a := &agent{id: "s1"}
	for _, step := range []struct {
		params string
		want   harness.ContextUsage
	}{
		{`{"sessionId":"s1","update":{"sessionUpdate":"usage_update","used":0,"size":100}}`, harness.ContextUsage{}},
		{`{"sessionId":"s1","update":{"sessionUpdate":"usage_update","used":10,"size":100}}`, harness.ContextUsage{Used: 10, Window: 100}},
		{`{"sessionId":"other","update":{"sessionUpdate":"usage_update","used":90,"size":100}}`, harness.ContextUsage{Used: 10, Window: 100}},
		{`{"sessionId":"s1","update":{"sessionUpdate":"usage_update","used":"many","size":100}}`, harness.ContextUsage{Used: 10, Window: 100}},
		{`{"sessionId":"s1","update":{"sessionUpdate":"usage_update","used":20}}`, harness.ContextUsage{Used: 20}},
	} {
		if err := a.update(json.RawMessage(step.params)); err != nil {
			t.Fatal(err)
		}
		if got := a.Context(); got != step.want {
			t.Fatalf("context after %s = %+v, want %+v", step.params, got, step.want)
		}
	}
}

func TestLiveMessagesBeforeTools(t *testing.T) {
	var seen []string
	opts := harness.Options{Secret: "sensitive", Host: harnesstest.Host{
		OnMessage:  func(m harness.LiveMessage) { seen = append(seen, m.Text, m.ReplyPrefix) },
		OnActivity: func(e harness.ActivityEvent) { seen = append(seen, e.ID) },
	}}
	a := &agent{id: "s1", options: opts, progress: harness.NewTracker(opts), answer: &strings.Builder{}}
	for _, data := range []string{
		`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"private"}}`,
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Checking sens"}}`,
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"itive"}}`,
		`{"sessionUpdate":"tool_call","toolCallId":"read","title":"read"}`,
		`{"sessionUpdate":"tool_call","toolCallId":"more","title":"more"}`,
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Testing"}}`,
		`{"sessionUpdate":"tool_call","toolCallId":"test","title":"test"}`,
		`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Done"}}`,
	} {
		if err := a.update(json.RawMessage(`{"sessionId":"s1","update":` + data + `}`)); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"Checking [redacted]", "Checking [redacted]", "read", "more", "Testing", "Checking [redacted]Testing", "test"}
	if !reflect.DeepEqual(seen, want) || a.answer.String() != "Checking sensitiveTestingDone" {
		t.Fatalf("seen = %q, answer = %q", seen, a.answer)
	}
}

func TestActivityEvidenceFromToolCalls(t *testing.T) {
	root := t.TempDir()
	file := filepath.ToSlash(filepath.Join(root, "a.go"))
	for _, step := range []struct {
		call   string
		action harness.Action
		paths  []string
	}{
		{`"title":"Edit ` + file + `"`, harness.ActionTool, nil},
		{`"title":"Edit","kind":"edit","locations":[{"path":"` + file + `"}],"rawInput":{"Path":"b.go","Content":"private"}`, harness.ActionEdit, []string{"a.go", "b.go"}},
		{`"title":"echo secret","kind":"execute","locations":[{"path":"a.go"}],"rawInput":{"CommandLine":"echo secret"}`, harness.ActionCommand, nil},
		{`"title":"private query","kind":"search","rawInput":{"Query":"private query"}`, harness.ActionSearch, nil},
		{`"title":"page","kind":"fetch","locations":[{"path":"https://example.com"}]`, harness.ActionWeb, nil},
		{`"title":"odd","kind":"read","rawInput":"text","locations":[{"path":"a.go"}]`, harness.ActionRead, []string{"a.go"}},
	} {
		var got []harness.ActivityEvent
		a := &agent{id: "s1", progress: harness.NewTracker(harness.Options{GrantRoot: root, WorkDir: root, Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) { got = append(got, e) }}})}
		for _, update := range []string{`"sessionUpdate":"tool_call",` + step.call, `"sessionUpdate":"tool_call_update","status":"failed"`} {
			if err := a.update(json.RawMessage(`{"sessionId":"s1","update":{"toolCallId":"x",` + update + `}}`)); err != nil {
				t.Fatal(err)
			}
		}
		if len(got) != 2 || !got[1].Done {
			t.Fatalf("events = %+v", got)
		}
		for _, activity := range got {
			if activity.Action != step.action || !reflect.DeepEqual(activity.Paths, step.paths) {
				t.Errorf("%s evidence = %q %q, want %q %q", step.call, activity.Action, activity.Paths, step.action, step.paths)
			}
		}
	}
}
