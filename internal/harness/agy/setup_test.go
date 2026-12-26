package agy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
)

func TestAgyACP(t *testing.T) {
	for _, mode := range []string{"orchestrator", "worker", "authentication", "quota", "resume", "load", "missing", "unsupported", "mismatch", "always", "exit"} {
		t.Run(mode, func(t *testing.T) {
			command := func(ctx context.Context, name string, args ...string) *exec.Cmd {
				if name != "agy" || !reflect.DeepEqual(args, []string{"acp"}) {
					t.Fatalf("unexpected command %s %v", name, args)
				}
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
				cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
				cmd.Stderr = os.Stderr
				return cmd
			}
			var executable, resume string
			if mode == "orchestrator" || mode == "resume" || mode == "load" {
				executable = "relay"
			}
			switch mode {
			case "resume", "load":
				resume = "native-session"
			case "missing", "unsupported", "mismatch":
				resume = "missing-session"
			}
			requested := false
			var progress []string
			var activities []harness.ActivityEvent
			var agy *agent
			approve := func(request harness.Permission) bool {
				prompt := request.Action + request.Detail
				requested = true
				if !strings.Contains(prompt, "[redacted]") || strings.Contains(prompt, "sensitive") {
					t.Errorf("permission prompt did not redact secret: %q", prompt)
					return false
				}
				if strings.Contains(prompt, "allow_always") != (mode == "always") {
					t.Errorf("permission prompt scope: %q", prompt)
					return false
				}
				if agy.ID() != "native-session" {
					t.Errorf("ID during turn = %q", agy.ID())
					return false
				}
				return mode == "orchestrator" || mode == "always"
			}
			agy, err := open(t.Context(), command, harness.Options{
				Executable: executable,
				Endpoint:   "localhost:8080",
				Secret:     "sensitive",
				Host: harnesstest.Host{
					OnApprove:  approve,
					OnProgress: func(tool string) { progress = append(progress, tool) },
					OnActivity: func(e harness.ActivityEvent) { activities = append(activities, e) },
				},
			}, "chosen", resume)
			if mode == "missing" || mode == "unsupported" || mode == "mismatch" {
				if !errors.Is(err, harness.ErrSessionNotFound) {
					t.Fatalf("expected missing session, got %v", err)
				}
				return
			}
			if mode == "authentication" {
				var hErr *harness.Error
				var rpcErr *acpRPCError
				if !errors.Is(err, harness.ErrAuth) || !errors.As(err, &hErr) || hErr.Harness != "agy" || hErr.Kind != harness.KindAuth || !errors.As(err, &rpcErr) || rpcErr.code != -32000 {
					t.Fatalf("expected authentication error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer agy.Close()
			if agy.ID() != "native-session" || agy.Model() != "chosen" || !reflect.DeepEqual(agy.models, []string{"default", "chosen"}) {
				t.Fatalf("unexpected session %q, model %q, models %v", agy.ID(), agy.Model(), agy.models)
			}
			got, err := agy.Turn(t.Context(), "hello")
			if mode == "exit" {
				if err == nil || !strings.Contains(err.Error(), "key [redacted]") || agy.Alive() {
					t.Fatalf("process failure = %v, alive = %t", err, agy.Alive())
				}
				return
			}
			if mode == "quota" {
				var hErr *harness.Error
				if !errors.Is(err, harness.ErrQuota) || !harness.Quota(err) || !errors.As(err, &hErr) || hErr.Harness != "agy" || hErr.Kind != harness.KindQuota || agy.ID() != "native-session" || got != "partial [redacted]" {
					t.Fatalf("expected quota error with session ID and partial text, got %q, %v, %q", got, err, agy.ID())
				}
				return
			}
			if !reflect.DeepEqual(progress, []string{"go test [redacted]", ""}) {
				t.Fatalf("progress = %q", progress)
			}
			wantAct := []harness.ActivityEvent{
				{ID: "t1", Step: harness.Step{Kind: harness.StepTool, Detail: "go test [redacted]"}, Done: false},
				{ID: "t1", Step: harness.Step{Kind: harness.StepTool, Detail: "go test [redacted]"}, Done: true},
			}
			if !reflect.DeepEqual(activities, wantAct) {
				t.Fatalf("activities = %+v, want %+v", activities, wantAct)
			}
			if got != "hello world" || err != nil || !requested {
				t.Fatalf("turn = %q, %v. Permission requested = %t", got, err, requested)
			}
		})
	}
}

func openEffortAgent(t *testing.T, model, effort string) (*agent, error) {
	t.Helper()
	return openEffort(t.Context(), "effort", model, harness.Options{Effort: effort})
}

func openEffort(ctx context.Context, mode, model string, options harness.Options) (*agent, error) {
	command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
		cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
		return cmd
	}
	return open(ctx, command, options, model, "")
}

func TestAgySetupEffort(t *testing.T) {
	for _, test := range []struct {
		name, model, effort, want string
		rejected                  bool
	}{
		{name: "native default on current model", want: "medium"},
		{name: "native default after model switch", model: "chosen", want: "low"},
		{name: "explicit", model: "chosen", effort: "high", want: "high"},
		{name: "not offered", model: "chosen", effort: "medium", rejected: true},
		{name: "rpc rejection", model: "chosen", effort: "denied", rejected: true},
		{name: "unapplied", model: "chosen", effort: "ignored", rejected: true},
		{name: "no thought level", model: "plain", effort: "high", rejected: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			agy, err := openEffortAgent(t, test.model, test.effort)
			if test.rejected {
				var failure *harness.Error
				if !errors.Is(err, harness.ErrEffortRejected) || !errors.As(err, &failure) || failure.Harness != "agy" {
					t.Fatalf("error = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer agy.Close()
			if got := agy.Effort(); got != test.want {
				t.Fatalf("effort = %q, want %q", got, test.want)
			}
		})
	}
}

func TestAgySetupEffortCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := openEffort(ctx, "effort-hang", "chosen", harness.Options{
		Effort: "high",
		Host:   harnesstest.Host{OnActivity: func(harness.ActivityEvent) { cancel() }},
	})
	if !errors.Is(err, context.Canceled) || errors.Is(err, harness.ErrEffortRejected) {
		t.Fatalf("error = %v", err)
	}
}

func TestAgySetEffort(t *testing.T) {
	agy, err := openEffortAgent(t, "chosen", "")
	if err != nil {
		t.Fatal(err)
	}
	defer agy.Close()
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, test := range []struct {
		ctx    context.Context
		effort string
		want   error
		after  string
	}{
		{t.Context(), "high", nil, "high"},
		{cancelled, "low", context.Canceled, "high"},
		{t.Context(), "", harness.ErrLiveEffortUnsupported, "high"},
		{t.Context(), "medium", harness.ErrEffortRejected, "high"},
		{t.Context(), "denied", harness.ErrEffortRejected, "high"},
		{t.Context(), "ignored", harness.ErrEffortRejected, "high"},
		{t.Context(), "low", nil, "low"},
	} {
		if err := agy.SetEffort(test.ctx, test.effort); !errors.Is(err, test.want) {
			t.Fatalf("SetEffort(%q) = %v, want %v", test.effort, err, test.want)
		}
		if got := agy.Effort(); got != test.after {
			t.Fatalf("effort after %q = %q, want %q", test.effort, got, test.after)
		}
	}
	if reply, err := agy.Turn(t.Context(), "hello"); err != nil || reply != "chosen:low" {
		t.Fatalf("turn = %q, %v", reply, err)
	}
	if err := (&agent{}).SetEffort(t.Context(), "high"); !errors.Is(err, harness.ErrLiveEffortUnsupported) {
		t.Fatalf("SetEffort without a session = %v", err)
	}
}
