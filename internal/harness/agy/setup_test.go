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
				{ID: "t1", Label: "go test [redacted]", Done: false},
				{ID: "t1", Label: "go test [redacted]", Done: true},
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
