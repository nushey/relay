package agy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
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
	command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
		cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
		return cmd
	}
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
		command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
			return cmd
		}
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

func TestToolCallsBecomeSteps(t *testing.T) {
	var events []harness.ActivityEvent
	options := harness.Options{Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) { events = append(events, e) }}}
	a := &agent{id: "s", progress: harness.NewTracker(options)}

	for _, tc := range []struct {
		call, status, failure string
		want                  harness.Step
	}{
		{`"kind":"execute","title":"Run tests","rawInput":{"CommandLine":"go test"}`, "failed", "failed", harness.Step{Kind: harness.StepRun, Detail: "go test"}},
		{`"kind":"edit","title":"Edit a.go","locations":[{"path":"a.go"}]`, "completed", "", harness.Step{Kind: harness.StepEdit, Detail: "a.go", Files: []string{"a.go"}}},
		{`"kind":"search","title":"func main"`, "completed", "", harness.Step{Kind: harness.StepSearch, Detail: "func main"}},
		{`"title":"publish"`, "completed", "", harness.Step{Kind: harness.StepTool, Detail: "publish"}},
	} {
		events = nil
		for _, update := range []string{`"sessionUpdate":"tool_call",` + tc.call, `"sessionUpdate":"tool_call_update","status":"` + tc.status + `"`} {
			if err := a.update(json.RawMessage(`{"sessionId":"s","update":{"toolCallId":"c",` + update + `}}`)); err != nil {
				t.Fatal(err)
			}
		}
		if want := []harness.ActivityEvent{{ID: "c", Step: tc.want}, {ID: "c", Step: tc.want, Failure: tc.failure, Done: true}}; !reflect.DeepEqual(events, want) {
			t.Errorf("events for %s = %+v, want %+v", tc.call, events, want)
		}
	}
}
