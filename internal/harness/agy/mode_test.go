package agy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/process"
)

func TestAgyModes(t *testing.T) {
	var args []string
	start := func(scenario string, mode harness.Mode) (*agent, error) {
		command := func(ctx context.Context, _ string, given ...string) *exec.Cmd {
			args = given
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+scenario)
			return cmd
		}
		return open(t.Context(), command, harness.Options{Mode: mode}, "chosen", "")
	}
	for scenario, mode := range map[string]harness.Mode{"mode:default": harness.ModeAsk, "mode:auto": harness.ModeAuto, "mode:yolo": harness.ModeYolo} {
		agy, err := start(scenario, mode)
		if err != nil {
			t.Fatal(scenario, err)
		}
		if answer, err := agy.Turn(t.Context(), "hello"); err != nil || answer != "hello world" {
			t.Fatal(scenario, answer, err)
		}
		agy.Close()
		if slices.Contains(args, "--dangerously-skip-permissions") != (mode == harness.ModeYolo) {
			t.Fatalf("%s arguments = %q", mode, args)
		}
	}
	if _, err := start("worker", harness.ModeAuto); !errors.Is(err, harness.ErrModeRejected) || !strings.Contains(err.Error(), "did not apply the auto mode") || !strings.Contains(err.Error(), "/mode ask") {
		t.Fatalf("unavailable mode error = %v", err)
	}
	if _, err := start("mode:reject-set", harness.ModeAuto); !errors.Is(err, harness.ErrModeRejected) || !strings.Contains(err.Error(), "mode denied") {
		t.Fatalf("rejected set_mode error = %v", err)
	}
}

func TestAgyLiveModeSwitching(t *testing.T) {
	start := func(scenario string, opts harness.Options) (*agent, error) {
		command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+scenario)
			return cmd
		}
		return open(t.Context(), command, opts, "chosen", "")
	}

	t.Run("switches ask <-> auto concurrently during session/prompt", func(t *testing.T) {
		started := make(chan struct{}, 1)
		var activities []harness.ActivityEvent
		agy, err := start("live-mode", harness.Options{
			Mode:   harness.ModeAsk,
			Secret: "sensitive",
			Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) {
				activities = append(activities, e)
				if !e.Done {
					select {
					case started <- struct{}{}:
					default:
					}
				}
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer agy.Close()

		type turnResult struct {
			text string
			err  error
		}
		done := make(chan turnResult, 1)
		go func() {
			text, err := agy.Turn(t.Context(), "hello")
			done <- turnResult{text, err}
		}()

		<-started
		if err := agy.SetMode(t.Context(), harness.ModeAuto); err != nil {
			t.Fatalf("SetMode(auto) = %v", err)
		}
		if err := agy.SetMode(t.Context(), harness.ModeYolo); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("SetMode(yolo) = %v, want ErrLiveModeUnsupported", err)
		}
		if err := agy.SetMode(t.Context(), harness.ModeAsk); err != nil {
			t.Fatalf("SetMode(ask) = %v", err)
		}
		res := <-done
		if res.err != nil || res.text != "auto,default" {
			t.Fatalf("turn = %q, %v", res.text, res.err)
		}
		wantAct := []harness.ActivityEvent{
			{ID: "lm1", Label: "running [redacted]", Done: false},
			{ID: "lm1", Label: "running [redacted]", Done: true},
		}
		if !reflect.DeepEqual(activities, wantAct) {
			t.Fatalf("activities = %+v, want %+v", activities, wantAct)
		}
	})

	t.Run("rejects live switch when launched in yolo or mode unavailable", func(t *testing.T) {
		agy, err := start("mode:yolo", harness.Options{Mode: harness.ModeYolo})
		if err != nil {
			t.Fatal(err)
		}
		defer agy.Close()
		if err := agy.SetMode(t.Context(), harness.ModeAsk); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("SetMode on yolo launch = %v, want ErrLiveModeUnsupported", err)
		}

		worker, err := start("worker", harness.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer worker.Close()
		if err := worker.SetMode(t.Context(), harness.ModeAuto); !errors.Is(err, harness.ErrModeRejected) {
			t.Fatalf("SetMode unavailable = %v, want ErrModeRejected", err)
		}
	})

	t.Run("maps RPC error to ErrModeRejected", func(t *testing.T) {
		started := make(chan struct{}, 1)
		agy, err := start("live-mode-reject", harness.Options{
			Mode: harness.ModeAsk,
			Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) {
				if !e.Done {
					select {
					case started <- struct{}{}:
					default:
					}
				}
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer agy.Close()

		done := make(chan error, 1)
		go func() {
			_, err := agy.Turn(t.Context(), "hello")
			done <- err
		}()
		<-started
		err = agy.SetMode(t.Context(), harness.ModeAuto)
		if !errors.Is(err, harness.ErrModeRejected) || !strings.Contains(err.Error(), "mode switch refused") {
			t.Fatalf("SetMode error = %v", err)
		}
		if turnErr := <-done; turnErr != nil {
			t.Fatalf("turn err = %v", turnErr)
		}
	})
}

func TestAgyModeChangeCancellation(t *testing.T) {
	start := func(t *testing.T, scenario string, opts harness.Options) *agent {
		command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+scenario)
			return cmd
		}
		agy, err := open(t.Context(), command, opts, "chosen", "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(agy.Close)
		return agy
	}
	cancelInFlight := func(t *testing.T, scenario string, grace time.Duration) (*agent, error) {
		read := make(chan struct{}, 2)
		agy := start(t, scenario, harness.Options{
			Mode: harness.ModeAsk,
			Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) {
				if !e.Done {
					read <- struct{}{}
				}
			}},
		})
		agy.grace = grace
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		turn, set := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := agy.Turn(ctx, "hello")
			turn <- err
		}()
		<-read
		go func() { set <- agy.SetMode(ctx, harness.ModeAuto) }()
		<-read
		cancel()
		if err := <-turn; !errors.Is(err, context.Canceled) {
			t.Fatalf("turn = %v", err)
		}
		return agy, <-set
	}

	t.Run("reports a late acknowledgement", func(t *testing.T) {
		agy, err := cancelInFlight(t, "live-mode-late-ack", process.DefaultGrace)
		if err != nil || !agy.Alive() {
			t.Fatalf("SetMode = %v, alive = %t", err, agy.Alive())
		}
	})
	t.Run("reports a late rejection", func(t *testing.T) {
		agy, err := cancelInFlight(t, "live-mode-late-reject", process.DefaultGrace)
		if !errors.Is(err, harness.ErrModeRejected) || !agy.Alive() {
			t.Fatalf("SetMode = %v, alive = %t", err, agy.Alive())
		}
	})
	t.Run("ends the process without an acknowledgement", func(t *testing.T) {
		agy, err := cancelInFlight(t, "live-mode-no-ack", 200*time.Millisecond)
		if !errors.Is(err, context.Canceled) || agy.Alive() {
			t.Fatalf("SetMode = %v, alive = %t", err, agy.Alive())
		}
	})
	t.Run("sends nothing once cancelled", func(t *testing.T) {
		agy := start(t, "mode:default", harness.Options{Mode: harness.ModeAsk})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := agy.SetMode(ctx, harness.ModeAuto); !errors.Is(err, context.Canceled) || !agy.Alive() {
			t.Fatalf("SetMode = %v, alive = %t", err, agy.Alive())
		}
		if answer, err := agy.Turn(t.Context(), "hello"); err != nil || answer != "hello world" {
			t.Fatalf("turn = %q, %v", answer, err)
		}
	})
}

type slowContext struct {
	context.Context
	exited <-chan struct{}
	skip   *atomic.Int32
}

func (c slowContext) Err() error {
	err := c.Context.Err()
	if err != nil && c.skip.Add(-1) < 0 {
		select {
		case <-c.exited:
		case <-time.After(time.Second):
		}
	}
	return err
}

func TestAgyGraceEndsWithTheReply(t *testing.T) {
	start := func(t *testing.T, scenario string) (*agent, chan struct{}) {
		command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+scenario)
			return cmd
		}
		read := make(chan struct{}, 2)
		agy, err := open(t.Context(), command, harness.Options{
			Mode: harness.ModeAsk,
			Host: harnesstest.Host{OnActivity: func(e harness.ActivityEvent) {
				if !e.Done {
					read <- struct{}{}
				}
			}},
		}, "chosen", "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(agy.Close)
		agy.grace = 500 * time.Millisecond
		return agy, read
	}
	slow := func(ctx context.Context, agy *agent, skip int32) slowContext {
		c := slowContext{ctx, agy.done, &atomic.Int32{}}
		c.skip.Store(skip)
		return c
	}

	t.Run("turn", func(t *testing.T) {
		agy, read := start(t, "live-mode-late-ack")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		turn, set := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := agy.Turn(slow(ctx, agy, 1), "hello")
			turn <- err
		}()
		<-read
		go func() { set <- agy.SetMode(t.Context(), harness.ModeAuto) }()
		<-read
		cancel()
		if err := <-turn; !errors.Is(err, context.Canceled) || !agy.Alive() {
			t.Fatalf("turn = %v, alive = %t", err, agy.Alive())
		}
		<-set
	})

	t.Run("rejected mode change", func(t *testing.T) {
		agy, read := start(t, "live-mode-late-reject")
		turnCtx, cancelTurn := context.WithCancel(t.Context())
		defer cancelTurn()
		setCtx, cancelSet := context.WithCancel(t.Context())
		defer cancelSet()
		turn, set := make(chan error, 1), make(chan error, 1)
		go func() {
			_, err := agy.Turn(turnCtx, "hello")
			turn <- err
		}()
		<-read
		go func() { set <- agy.SetMode(slow(setCtx, agy, 0), harness.ModeAuto) }()
		<-read
		cancelSet()
		cancelTurn()
		if err := <-set; !errors.Is(err, harness.ErrModeRejected) || !agy.Alive() {
			t.Fatalf("SetMode = %v, alive = %t", err, agy.Alive())
		}
		<-turn
	})
}
