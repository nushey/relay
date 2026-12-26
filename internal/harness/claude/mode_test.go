package claude

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
)

func TestClaudeModes(t *testing.T) {
	for _, test := range []struct {
		mode     harness.Mode
		reported string
		flags    []string
		fails    bool
	}{
		{harness.ModeAsk, "default", []string{"--permission-mode=manual", `--settings={"permissions":{"ask":["Bash","PowerShell","Edit","Write","NotebookEdit"]}}`, "--allow-dangerously-skip-permissions"}, false},
		{harness.ModeAuto, "auto", []string{"--permission-mode=auto", "--allow-dangerously-skip-permissions"}, false},
		{harness.ModeYolo, "bypassPermissions", []string{"--permission-mode=bypassPermissions", "--allow-dangerously-skip-permissions"}, false},
		{harness.ModeAsk, "bypassPermissions", nil, true},
		{harness.ModeAuto, "default", nil, true},
	} {
		t.Setenv("RELAY_TEST_MODE", test.reported)
		var flags []string
		fake := fakeClaude(t, "orchestrator")
		command := func(ctx context.Context, name string, args ...string) *exec.Cmd {
			flags = args
			return fake(ctx, name, args...)
		}
		claude, err := open(t.Context(), command, harness.Options{Mode: test.mode}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()
		_, err = claude.Turn(t.Context(), "hello")
		if test.fails != (err != nil) || test.fails && !strings.Contains(err.Error(), "did not apply the "+string(test.mode)+" mode") {
			t.Fatalf("%s reported as %s: %v", test.mode, test.reported, err)
		}
		if !test.fails && !reflect.DeepEqual(flags[7:len(flags)-1], test.flags) {
			t.Fatalf("flags = %q", flags)
		}
	}
}

func TestClaudeLiveModeSwitching(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	t.Run("idle returns ErrLiveModeUnsupported", func(t *testing.T) {
		claude, err := open(ctx, fakeClaude(t, "live-mode"), harness.Options{Mode: harness.ModeAsk}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()
		if err := claude.SetMode(ctx, harness.ModeAuto); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("idle SetMode = %v, want ErrLiveModeUnsupported", err)
		}
	})

	t.Run("switches ask -> auto -> yolo -> ask mid-turn and emits yolo activity", func(t *testing.T) {
		t.Setenv("RELAY_TEST_MODE", "default")
		started := make(chan struct{}, 1)
		var activities []harness.ActivityEvent
		opts := harness.Options{
			Mode:   harness.ModeAsk,
			Secret: "test-secret",
			Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) {
				activities = append(activities, e)
				if !e.Done {
					select {
					case started <- struct{}{}:
					default:
					}
				}
			}},
		}
		claude, err := open(ctx, fakeClaude(t, "live-mode"), opts, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()

		type turnResult struct {
			text string
			err  error
		}
		done := make(chan turnResult, 1)
		go func() {
			text, err := claude.Turn(ctx, "work")
			done <- turnResult{text, err}
		}()

		<-started
		for _, next := range []harness.Mode{harness.ModeAuto, harness.ModeYolo, harness.ModeAsk} {
			if err := claude.SetMode(ctx, next); err != nil {
				t.Fatalf("SetMode(%s) = %v", next, err)
			}
		}
		res := <-done
		if res.err != nil || res.text != "auto,bypassPermissions,manual" {
			t.Fatalf("turn = %q, %v", res.text, res.err)
		}
		wantAct := []harness.ActivityEvent{
			{ID: "m1", Step: harness.Step{Kind: harness.StepRun, Detail: "echo [redacted]"}, Done: false},
			{ID: "m1", Step: harness.Step{Kind: harness.StepRun, Detail: "echo [redacted]"}, Done: true},
		}
		if !reflect.DeepEqual(activities, wantAct) {
			t.Fatalf("activities = %+v, want %+v", activities, wantAct)
		}
	})

	t.Run("blocks live switch into ask when launched without ask rules", func(t *testing.T) {
		t.Setenv("RELAY_TEST_MODE", "auto")
		started := make(chan struct{}, 1)
		opts := harness.Options{
			Mode: harness.ModeAuto,
			Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) {
				if !e.Done {
					select {
					case started <- struct{}{}:
					default:
					}
				}
			}},
		}
		claude, err := open(ctx, fakeClaude(t, "live-mode"), opts, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()

		done := make(chan error, 1)
		go func() {
			_, err := claude.Turn(ctx, "work")
			done <- err
		}()
		<-started
		if err := claude.SetMode(ctx, harness.ModeAsk); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("SetMode(ask) from auto launch = %v, want ErrLiveModeUnsupported", err)
		}
		for _, next := range []harness.Mode{harness.ModeYolo, harness.ModeAuto, harness.ModeYolo} {
			if err := claude.SetMode(ctx, next); err != nil {
				t.Fatalf("SetMode(%s) = %v", next, err)
			}
		}
		if err := <-done; err != nil {
			t.Fatalf("turn err = %v", err)
		}
	})

	t.Run("reports rejected control_response as ErrModeRejected", func(t *testing.T) {
		started := make(chan struct{}, 1)
		opts := harness.Options{Mode: harness.ModeAsk, Host: harnesstest.Host{OnActivity: func(harness.ActivityEvent) { started <- struct{}{} }}}
		claude, err := open(ctx, fakeClaude(t, "live-mode-reject"), opts, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()

		done := make(chan error, 1)
		go func() {
			_, err := claude.Turn(ctx, "work")
			done <- err
		}()
		<-started
		err = claude.SetMode(ctx, harness.ModeAuto)
		if !errors.Is(err, harness.ErrModeRejected) || !strings.Contains(err.Error(), "permission mode forbidden") {
			t.Fatalf("SetMode error = %v", err)
		}
		if turnErr := <-done; turnErr != nil {
			t.Fatalf("turn err = %v", turnErr)
		}
	})

	t.Run("emits activity in yolo mode", func(t *testing.T) {
		t.Setenv("RELAY_TEST_MODE", "bypassPermissions")
		var activities []harness.ActivityEvent
		claude, err := open(ctx, fakeClaude(t, "orchestrator"), harness.Options{
			Mode:   harness.ModeYolo,
			Secret: "test-secret",
			Host:   harnesstest.Host{OnActivity: func(e harness.ActivityEvent) { activities = append(activities, e) }},
		}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()
		if _, err := claude.Turn(ctx, "work"); err != nil {
			t.Fatal(err)
		}
		want := []harness.ActivityEvent{
			{ID: "t1", Step: harness.Step{Kind: harness.StepRun, Detail: "go test ./... [redacted]"}, Done: false},
			{ID: "t1", Step: harness.Step{Kind: harness.StepRun, Detail: "go test ./... [redacted]"}, Done: true},
		}
		if !reflect.DeepEqual(activities, want) {
			t.Fatalf("yolo activities = %+v, want %+v", activities, want)
		}
	})
}

type replyingContext struct {
	context.Context
	reply func()
}

func (c replyingContext) Done() <-chan struct{} {
	c.reply()
	return c.Context.Done()
}

func TestClaudeSetModeKeepsDeliveredReply(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, test := range []struct {
		name    string
		ctx     context.Context
		closes  bool
		subtype string
		want    error
		mode    harness.Mode
	}{
		{"rejection before the turn closes", t.Context(), true, "error", harness.ErrModeRejected, harness.ModeAsk},
		{"success before the turn closes", t.Context(), true, "success", nil, harness.ModeAuto},
		{"rejection before cancellation", cancelled, false, "error", harness.ErrModeRejected, harness.ModeAsk},
		{"success before cancellation", cancelled, false, "success", nil, harness.ModeAuto},
	} {
		t.Run(test.name, func(t *testing.T) {
			for range 100 {
				active := &activeTurn{
					in:      json.NewEncoder(io.Discard),
					pending: make(map[string]chan controlResponse),
					done:    make(chan struct{}),
				}
				claude := &agent{mode: harness.ModeAsk, active: active}
				ctx := replyingContext{test.ctx, func() {
					active.deliver(controlResponse{RequestID: "relay-mode-1", Subtype: test.subtype})
					if test.closes {
						active.close()
					}
				}}
				if err := claude.SetMode(ctx, harness.ModeAuto); !errors.Is(err, test.want) || claude.mode != test.mode {
					t.Fatalf("SetMode = %v with mode %s, want %v with mode %s", err, claude.mode, test.want, test.mode)
				}
			}
		})
	}
}

func TestClaudeExitDuringApproval(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	releaseStale, releaseNext := make(chan struct{}), make(chan struct{})
	asked := make(chan struct{}, 2)
	var approvals atomic.Int32
	options := harness.Options{Mode: harness.ModeAsk, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool {
		release := releaseStale
		if approvals.Add(1) > 1 {
			release = releaseNext
		}
		asked <- struct{}{}
		<-release
		return true
	}}}
	scenario := "exit-during-approval"
	command := func(ctx context.Context, name string, args ...string) *exec.Cmd {
		return fakeClaude(t, scenario)(ctx, name, args...)
	}
	claude, err := open(ctx, command, options, "", "")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	turn := func() {
		_, err := claude.Turn(ctx, "work")
		done <- err
	}
	go turn()
	<-asked
	select {
	case err = <-done:
	case <-ctx.Done():
		close(releaseStale)
		<-done
		t.Fatal("turn kept waiting for an approval after the CLI exited")
	}
	if err == nil || !strings.Contains(err.Error(), "exited before completing") {
		t.Fatalf("turn error = %v", err)
	}

	scenario = "blocked-permission"
	go turn()
	<-asked
	close(releaseStale)
	err = claude.SetMode(ctx, harness.ModeAuto)
	close(releaseNext)
	if err != nil {
		t.Fatalf("SetMode in the next turn = %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("next turn = %v", err)
	}
	claude.Close()
}

func TestClaudeSetModeDuringOpenPermission(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	asked, release := make(chan struct{}), make(chan struct{})
	claude, err := open(ctx, fakeClaude(t, "blocked-permission"), harness.Options{Mode: harness.ModeAsk, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool {
		close(asked)
		<-release
		return true
	}}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer claude.Close()
	done := make(chan error, 1)
	go func() {
		_, err := claude.Turn(ctx, "work")
		done <- err
	}()
	<-asked
	err = claude.SetMode(ctx, harness.ModeAuto)
	close(release)
	if err != nil {
		t.Fatalf("SetMode during an open prompt = %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
