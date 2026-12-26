package claude

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/testkit"
)

func TestClaudeNativeID(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := open(ctx, fakeClaude(t, "orchestrator"), harness.Options{}, "", "missing-id"); !errors.Is(err, harness.ErrSessionNotFound) {
		t.Fatalf("missing session error = %v", err)
	}
	fake := fakeClaude(t, "failed-turn")
	var flags []string
	command := func(ctx context.Context, executable string, args ...string) *exec.Cmd {
		if args[0] == "--print" {
			flags = append(flags, args[len(args)-1])
		}
		return fake(ctx, executable, args...)
	}
	claude, err := open(ctx, command, harness.Options{}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	defer claude.Close()
	id := claude.ID()
	if !regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`).MatchString(id) {
		t.Fatalf("ID before the first turn = %q", id)
	}
	for range 2 {
		if result, err := claude.Turn(ctx, "work"); err == nil || !strings.Contains(err.Error(), "provider diagnostic") || result != "" || claude.ID() != id {
			t.Fatalf("failed turn = %q, %v, ID = %q", result, err, claude.ID())
		}
	}
	if !reflect.DeepEqual(flags, []string{"--session-id=" + id, "--resume=" + id}) {
		t.Fatalf("session flags = %v", flags)
	}
}

func TestClaudeSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	fake := fakeClaude(t, "orchestrator")
	var turns [][]string
	var paths []string
	var toolNames []string
	command := func(ctx context.Context, executable string, args ...string) *exec.Cmd {
		if args[0] == "--print" && !slices.Contains(args, "--no-session-persistence") {
			turns = append(turns, args)
			for i, arg := range args {
				if strings.Contains(arg, "test-secret") || arg == "--strict-mcp-config" {
					t.Fatalf("unexpected Claude Code argument %q", arg)
				}
				if arg != "--mcp-config" {
					continue
				}
				path := args[i+1]
				paths = append(paths, path)
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				var config struct {
					Servers map[string]struct {
						Command string            `json:"command"`
						Args    []string          `json:"args"`
						Env     map[string]string `json:"env"`
					} `json:"mcpServers"`
				}
				if err := json.Unmarshal(data, &config); err != nil || len(config.Servers) != 1 {
					t.Fatalf("invalid session MCP configuration: %v", err)
				}
				for name, server := range config.Servers {
					toolNames = append(toolNames, name)
					if !strings.HasPrefix(name, "relay_") || server.Command != "relay-executable" ||
						!reflect.DeepEqual(server.Args, []string{"mcp"}) ||
						!reflect.DeepEqual(server.Env, map[string]string{"RELAY_ENDPOINT": "test-endpoint", "RELAY_SECRET": "test-secret"}) {
						t.Fatal("incorrect session MCP configuration")
					}
				}
			}
		}
		return fake(ctx, executable, args...)
	}
	var progress []string
	var activities []harness.ActivityEvent
	report := func(tool string) { progress = append(progress, tool) }
	activity := func(e harness.ActivityEvent) { activities = append(activities, e) }
	claude, err := open(ctx, command, harness.Options{Executable: "relay-executable", Endpoint: "test-endpoint", Secret: "test-secret", Host: harnesstest.Host{OnProgress: report, OnActivity: activity}}, "requested-model", "")
	if err != nil {
		t.Fatal(err)
	}
	defer claude.Close()
	id := claude.ID()
	for _, input := range []string{"first", "second"} {
		answer, err := claude.Turn(ctx, input)
		if err != nil || answer != "finished" || claude.Model() != "observed-provider-model" || claude.ID() != id {
			t.Fatalf("turn %q returned %q, %q, %q, %v", input, answer, claude.Model(), claude.ID(), err)
		}
	}
	if want := []string{"Running go test ./... [redacted]", "", "Running go test ./... [redacted]", ""}; !reflect.DeepEqual(progress, want) {
		t.Fatalf("progress = %q", progress)
	}
	wantAct := []harness.ActivityEvent{
		{ID: "t1", Step: harness.Step{Kind: harness.StepRun, Detail: "go test ./... [redacted]"}, Done: false},
		{ID: "t1", Step: harness.Step{Kind: harness.StepRun, Detail: "go test ./... [redacted]"}, Done: true},
		{ID: "t1", Step: harness.Step{Kind: harness.StepRun, Detail: "go test ./... [redacted]"}, Done: false},
		{ID: "t1", Step: harness.Step{Kind: harness.StepRun, Detail: "go test ./... [redacted]"}, Done: true},
	}
	if !reflect.DeepEqual(activities, wantAct) {
		t.Fatalf("activities = %+v, want %+v", activities, wantAct)
	}
	claude.Close()
	if _, err := claude.Turn(ctx, "after close"); !errors.Is(err, context.Canceled) {
		t.Fatalf("closed session returned %v", err)
	}
	worker, err := open(ctx, command, harness.Options{}, "", id)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close()
	if _, err := worker.Turn(ctx, "resumed"); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || toolNames[0] != toolNames[1] {
		t.Fatalf("expected two turns with one stable session server name, got %v", toolNames)
	}
	for _, path := range paths {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("temporary MCP configuration still exists: %v", err)
		}
	}
	allowed := "--allowedTools=" + strings.Join(readOnlyTools(toolNames[0]), ",")
	for i, want := range [][]string{
		{"--allow-dangerously-skip-permissions", "--model=requested-model", "--session-id=" + id, "--mcp-config", paths[0], allowed},
		{"--allow-dangerously-skip-permissions", "--model=requested-model", "--resume=" + id, "--mcp-config", paths[1], allowed},
		{"--allow-dangerously-skip-permissions", "--resume=" + id},
	} {
		if got := turns[i][7:]; !reflect.DeepEqual(got, want) {
			t.Fatalf("turn %d flags = %v, want %v", i, got, want)
		}
	}
}

func TestClaudeCancel(t *testing.T) {
	scenario := "hang"
	var flags [][]string
	missing := false
	command := func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if args[0] == "--print" && !slices.Contains(args, "--no-session-persistence") {
			flags = append(flags, args[7:])
		}
		if missing && slices.Contains(args, "--no-session-persistence") {
			args = append(args, "--resume=missing-id")
		}
		return fakeClaude(t, scenario)(ctx, name, args...)
	}
	for _, missing = range []bool{false, true} {
		scenario, flags = "hang", nil
		claude, err := open(t.Context(), command, harness.Options{}, "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer claude.Close()
		id := claude.ID()
		testkit.CancelWithChild(t, func(ctx context.Context) error {
			_, err := claude.Turn(ctx, "first")
			return err
		})
		if !claude.Alive() {
			t.Fatal("cancelled session reported dead")
		}
		scenario = "orchestrator"
		if answer, err := claude.Turn(t.Context(), "second"); err != nil || answer != "finished" {
			t.Fatalf("next turn = %q, %v", answer, err)
		}
		want := "--resume=" + id
		if missing {
			want = "--session-id=" + claude.ID()
		}
		if (claude.ID() != id) != missing || len(flags) != 2 || flags[1][0] != "--allow-dangerously-skip-permissions" || flags[1][1] != want {
			t.Fatalf("missing = %t, ID = %q, flags = %v", missing, claude.ID(), flags)
		}
	}
}

func TestClaudeCloseWaitsForTurn(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var config string
	fake := fakeClaude(t, "hang")
	command := func(ctx context.Context, name string, args ...string) *exec.Cmd {
		if i := slices.Index(args, "--mcp-config"); i >= 0 {
			config = args[i+1]
		}
		return fake(ctx, name, args...)
	}
	claude, err := open(t.Context(), command, harness.Options{Executable: "relay-executable", Host: harnesstest.Host{OnProgress: func(string) {
		close(entered)
		<-release
	}}}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	testkit.CancelWithChild(t, func(ctx context.Context) error {
		result := make(chan error, 1)
		go func() {
			_, err := claude.Turn(context.WithoutCancel(ctx), "first")
			result <- err
		}()
		<-entered
		<-ctx.Done()
		closed := make(chan struct{})
		go func() {
			defer close(closed)
			claude.Close()
			if _, err := os.Stat(config); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("Close returned before the turn finished: %v", err)
			}
		}()
		<-claude.lifetime.Done()
		select {
		case <-closed:
			t.Error("Close returned while the turn was running")
		case <-time.After(100 * time.Millisecond):
		}
		close(release)
		<-closed
		return <-result
	})
}

func TestClaudeResumeRejectsFailedInitialization(t *testing.T) {
	for _, test := range []struct{ scenario, want string }{
		{"init-other-request", "exited before completing"},
		{"init-error", "initialize failed: refused [redacted]"},
		{"init-error-result", "initialize failed: broken [redacted]"},
	} {
		t.Run(test.scenario, func(t *testing.T) {
			claude, err := open(t.Context(), fakeClaude(t, test.scenario), harness.Options{Secret: "test-secret"}, "", "original-thread")
			if err == nil {
				claude.Close()
				t.Fatal("accepted a session that failed to initialize")
			}
			if errors.Is(err, harness.ErrSessionNotFound) || !strings.Contains(err.Error(), test.want) || strings.Contains(err.Error(), "test-secret") {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}
