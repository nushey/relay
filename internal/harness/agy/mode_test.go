package agy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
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

	asked := false
	a := &agent{id: "s", options: harness.Options{Mode: harness.ModeYolo, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool { asked = true; return false }}}}
	params := json.RawMessage(`{"sessionId":"s","toolCall":{},"options":[{"optionId":"forever","kind":"allow_always"},{"optionId":"no","kind":"reject_once"}]}`)
	if reply := encodeReply(t, a.reply(acpFrame{ID: json.RawMessage(`1`), Method: "session/request_permission", Params: params})); !asked || !strings.Contains(reply, `"optionId":"no"`) {
		t.Fatalf("permanent approval = %s, asked = %t", reply, asked)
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
