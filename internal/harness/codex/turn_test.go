package codex

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/harness/process"
	"github.com/nushey/relay/internal/testkit"
)

func TestLiveMessagesBeforeApproval(t *testing.T) {
	var messages []harness.LiveMessage
	var atApproval []int
	var approvals []harness.Permission
	c, err := openTest(t, "messages", harness.Options{Host: harnesstest.Host{
		OnMessage: func(m harness.LiveMessage) { messages = append(messages, m) },
		OnActivity: func(e harness.ActivityEvent) {
			if len(messages) != 1 {
				t.Errorf("messages before activity %+v = %+v", e, messages)
			}
		},
		OnApprove: func(p harness.Permission) bool {
			approvals = append(approvals, p)
			atApproval = append(atApproval, len(messages))
			return false
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	answer, err := c.Turn(t.Context(), "delegate")
	if len(approvals) != 2 || !reflect.DeepEqual(approvals[0].Paths, []string{"a.go"}) {
		t.Errorf("approvals = %+v", approvals)
	}
	want := []harness.LiveMessage{{Text: "Checking [redacted]"}, {Text: "First finding", ReplyPrefix: "First finding"}, {Text: "Checking more"}}
	if err != nil || answer != "First finding\n\nDone" || !reflect.DeepEqual(atApproval, []int{1, len(want)}) || !reflect.DeepEqual(messages, want) {
		t.Fatalf("messages = %+v (%v before approvals), reply = %q, err = %v", messages, atApproval, answer, err)
	}
}

func TestUnphasedMessagesBeforeToolsAndApprovals(t *testing.T) {
	var seen []string
	var messages []harness.LiveMessage
	c, err := openTest(t, "unphased", harness.Options{Host: harnesstest.Host{
		OnMessage: func(m harness.LiveMessage) {
			messages = append(messages, m)
			seen = append(seen, m.Text)
		},
		OnActivity: func(e harness.ActivityEvent) {
			if !e.Done {
				seen = append(seen, "tool "+e.ID)
			}
		},
		OnApprove: func(p harness.Permission) bool {
			seen = append(seen, "approval")
			return false
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	answer, err := c.Turn(t.Context(), "delegate")
	parts := []string{"I will run [redacted] tests first.", "Tests failed, checking the lock.", "I need permission.", "Permission noted.", "Done"}
	want := []string{
		parts[0], "tool c1", "approval",
		parts[1], "tool c2",
		"approval", "approval", parts[2], "approval",
		parts[3], "Checking more",
	}
	if err != nil || answer != strings.Join(parts, "\n\n") || !reflect.DeepEqual(seen, want) {
		t.Fatalf("seen = %q, reply = %q, err = %v", seen, answer, err)
	}
	for i, shown := range map[int]int{0: 1, 1: 2, 2: 3, 3: 4} {
		if prefix := strings.Join(parts[:shown], "\n\n"); messages[i].ReplyPrefix != prefix {
			t.Errorf("message %d prefix = %q, want %q", i, messages[i].ReplyPrefix, prefix)
		}
	}
}

func TestCodexAppServer(t *testing.T) {
	t.Run("identifies SQLite startup failure without leaking stderr", func(t *testing.T) {
		c, err := openTest(t, "sqlite", harness.Options{})
		if c != nil {
			c.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "SQLite") || strings.Contains(err.Error(), "private-path") {
			t.Fatalf("startup error = %v", err)
		}
	})
	t.Run("preserves events received before start acknowledgement", func(t *testing.T) {
		var progress []string
		var activities []harness.ActivityEvent
		c, err := openTest(t, "early", harness.Options{
			Host: harnesstest.Host{
				OnProgress: func(tool string) { progress = append(progress, tool) },
				OnActivity: func(e harness.ActivityEvent) { activities = append(activities, e) },
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		answer, err := c.Turn(t.Context(), "delegate")
		if err != nil || answer != "immediate" {
			t.Fatalf("early answer = %q, %v", answer, err)
		}
		if !reflect.DeepEqual(progress, []string{"Command: go vet [redacted]", ""}) {
			t.Fatalf("progress = %q", progress)
		}
		wantAct := []harness.ActivityEvent{
			{ID: "c1", Label: "Command: go vet [redacted]", Action: harness.ActionCommand, Done: false},
			{ID: "c1", Label: "Command: go vet [redacted]", Action: harness.ActionCommand, Done: true},
		}
		if !reflect.DeepEqual(activities, wantAct) {
			t.Fatalf("activities = %+v, want %+v", activities, wantAct)
		}
		if err := c.SetMode(t.Context(), harness.ModeAuto); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("SetMode = %v, want ErrLiveModeUnsupported", err)
		}
	})
	t.Run("continues the same thread after approval", func(t *testing.T) {
		var approval string
		c, err := openTest(t, "chatgpt", harness.Options{Host: harnesstest.Host{OnApprove: func(request harness.Permission) bool {
			approval = request.Action + ": " + request.Detail
			return false
		}}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if c.Model() != "requested-model" {
			t.Fatalf("model = %q", c.Model())
		}
		for _, input := range []string{"delegate", "read result"} {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			answer, err := c.Turn(ctx, input)
			cancel()
			if err != nil || answer != "answer to "+input {
				t.Fatalf("Turn(%q) = %q, %v", input, answer, err)
			}
		}
		if approval != "run a command: check the project\nReason: [redacted]" {
			t.Fatalf("approval = %q", approval)
		}
		if c.Model() != "reported-model" {
			t.Fatalf("rerouted model = %q", c.Model())
		}
	})
	t.Run("rejects API key authentication", func(t *testing.T) {
		c, err := openTest(t, "apiKey", harness.Options{})
		if c != nil {
			c.Close()
		}
		if err == nil || !strings.Contains(err.Error(), "ChatGPT sign-in") {
			t.Fatalf("start error = %v", err)
		}
	})
	t.Run("returns an error on process exit during a turn", func(t *testing.T) {
		c, err := openTest(t, "exit", harness.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if !c.Alive() {
			t.Fatal("process reported dead before the turn")
		}
		_, err = c.Turn(ctx, "delegate")
		if err == nil || !strings.Contains(err.Error(), "without confirmation") || !strings.Contains(err.Error(), "key [redacted]\nlast diagnostic") || len(err.Error()) > 1000 {
			t.Fatalf("turn error = %v", err)
		}
		if c.Alive() {
			t.Fatal("dead process reported alive")
		}
	})
	t.Run("resumes a native thread with the session MCP", func(t *testing.T) {
		c, err := openTest(t, "resume", harness.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if c.ID() != "thread-1" {
			t.Fatalf("resumed ID = %q", c.ID())
		}
		answer, err := c.Turn(t.Context(), "delegate")
		if err != nil || answer != "immediate" {
			t.Fatalf("resumed answer = %q, %v", answer, err)
		}
	})
	for _, mode := range []string{"quota", "spend"} {
		t.Run("opens a worker without Relay MCP and distinguishes "+mode+" exhaustion keeping partial text", func(t *testing.T) {
			c, err := openTest(t, mode, harness.Options{})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if c.Model() != "requested-model" {
				t.Fatalf("native default model = %q", c.Model())
			}
			text, err := c.Turn(t.Context(), "delegate")
			var hErr *harness.Error
			if !errors.Is(err, harness.ErrQuota) || !errors.As(err, &hErr) || hErr.Harness != "codex" || hErr.Kind != harness.KindQuota || !harness.Quota(err) || !strings.Contains(err.Error(), "usage exhausted") || text != "partial work" {
				t.Fatalf("quota turn = %q, %v", text, err)
			}
			if c.ID() != "thread-1" {
				t.Fatalf("ID after failed turn = %q", c.ID())
			}
		})
	}
	for _, mode := range []string{"missing", "mismatch"} {
		t.Run("resume "+mode, func(t *testing.T) {
			c, err := openTest(t, mode, harness.Options{})
			if c != nil {
				c.Close()
			}
			if !errors.Is(err, harness.ErrSessionNotFound) {
				t.Fatalf("resume error = %v", err)
			}
		})
	}
	t.Run("answers native questions apart from approvals and elicitations", func(t *testing.T) {
		var c *agent
		var asked [][]harness.Question
		var notices, approvals []string
		options := harness.Options{
			Host: harnesstest.Host{
				OnApprove: func(request harness.Permission) bool {
					approvals = append(approvals, request.Detail)
					return false
				},
				OnAsk: func(questions []harness.Question) (map[string][]string, bool) {
					if c.ID() != "thread-1" {
						t.Errorf("ID during turn = %q", c.ID())
					}
					asked = append(asked, questions)
					if len(asked) == 2 {
						return nil, false
					}
					return map[string][]string{"scope": {"Narrow"}, "token": {"typed [redacted]"}}, true
				},
				OnNotify: func(message string) { notices = append(notices, message) },
			},
		}
		var err error
		c, err = openTest(t, "question", options)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		answer, err := c.Turn(t.Context(), "delegate")
		if err != nil || answer != "answer to delegate" {
			t.Fatalf("turn = %q, %v", answer, err)
		}
		want := []harness.Question{
			{ID: "scope", Header: "Scope", Text: "Which scope?", Choices: []harness.Choice{{Label: "Narrow", Description: "Only this file"}, {Label: "Wide", Description: "Whole project"}}, Other: true},
			{ID: "token", Header: "Token", Text: "Paste [redacted]", Secret: true},
		}
		if len(asked) != 2 || !reflect.DeepEqual(asked[0], want) || len(asked[1]) != 1 || asked[1][0].ID != "retry" {
			t.Fatalf("questions = %+v", asked)
		}
		if len(approvals) != 1 || !strings.Contains(approvals[0], "check the project") {
			t.Fatalf("approvals = %q", approvals)
		}
		if len(notices) != 1 || !strings.Contains(notices[0], "docs") || !strings.Contains(notices[0], "Sign in") || strings.Contains(notices[0], "bridge-secret") {
			t.Fatalf("notices = %q", notices)
		}
	})
	t.Run("waits for the interrupt and ends the process", func(t *testing.T) {
		c, err := openTest(t, "cancel", harness.Options{})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(100*time.Millisecond, cancel)
		start := time.Now()
		text, err := c.Turn(ctx, "delegate")
		if !errors.Is(err, context.Canceled) || text != "partial" || time.Since(start) >= c.grace || c.Alive() || c.ID() != "thread-1" {
			t.Fatalf("cancelled turn = %q, %v after %s, alive = %t", text, err, time.Since(start), c.Alive())
		}
	})
	for _, mode := range []string{"cancel-child", "stuck"} {
		t.Run("leaves no command running when cancelled: "+mode, func(t *testing.T) {
			testkit.CancelWithChild(t, func(ctx context.Context) error {
				c, err := openTest(t, mode, harness.Options{})
				if err != nil {
					return err
				}
				c.grace = 200 * time.Millisecond
				_, err = c.Turn(ctx, "delegate")
				return err
			})
		})
	}
	t.Run("releases a blocked prompt", func(t *testing.T) {
		testkit.CancelWithChild(t, func(ctx context.Context) error {
			c, err := openTest(t, "blocked", harness.Options{})
			if err != nil {
				return err
			}
			t.Cleanup(c.Close)
			c.grace = 200 * time.Millisecond
			_, err = c.Turn(ctx, strings.Repeat("a", 4<<20))
			return err
		})
	})
	t.Run("cancels questions without a callback", func(t *testing.T) {
		got := sent(t, harness.Options{}, `{"id":"q","method":"item/tool/requestUserInput","params":{"questions":[{"id":"a","question":"?"}]}}`)
		if got != `{"error":{"code":-32800,"message":"The user cancelled the request"},"id":"q"}`+"\n" {
			t.Fatalf("reply = %q", got)
		}
	})
}
func TestCodexTurnEffortRejection(t *testing.T) {
	c, err := openTest(t, "effort", harness.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetEffort(t.Context(), "bogus"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Turn(t.Context(), "delegate"); !errors.Is(err, harness.ErrEffortRejected) || c.Effort() != "medium" {
		t.Fatalf("rejected turn = %v with effort %q", err, c.Effort())
	}
	if answer, err := c.Turn(t.Context(), "delegate"); err != nil || answer != "1 <nil> <nil>" {
		t.Fatalf("turn after rejection = %q, %v", answer, err)
	}
	if err := c.SetEffort(t.Context(), "broken"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Turn(t.Context(), "delegate"); err == nil || errors.Is(err, harness.ErrEffortRejected) || c.Effort() != "broken" {
		t.Fatalf("failed turn = %v with effort %q", err, c.Effort())
	}
}

func TestCodexTurnEffortErrorClassification(t *testing.T) {
	for message, rejected := range map[string]bool{
		"best effort retry failed":            false,
		"Reasoning Effort is not available":   true,
		"invalid effort value":                true,
		"unsupported effort":                  true,
		"unknown effort":                      true,
		"effort is not supported":             true,
		"effort not offered by this model":    true,
		"effort rejected":                     true,
		"unrecognized effort":                 true,
		"effort disallowed":                   true,
		"unsupported model, retry is allowed": false,
	} {
		t.Run(message, func(t *testing.T) {
			response := `{"id":1,"error":{"code":-32600,"message":"` + message + `"}}`
			p, err := process.Start[rpcMessage](t.Context(), process.Spec{Name: "Codex", Command: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
				return exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCodexProcess$", "--", "record", response)
			}})
			if err != nil {
				t.Fatal(err)
			}
			c := &agent{Process: p, pendingEffort: "high"}
			defer c.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			_, err = c.turn(ctx, ctx, "delegate")
			kind, pending := harness.KindProtocol, "high"
			if rejected {
				kind, pending = harness.KindEffortRejected, ""
			}
			var failure *harness.Error
			if !errors.As(err, &failure) || failure.Kind != kind || errors.Is(err, harness.ErrEffortRejected) != rejected {
				t.Fatalf("turn error = %v, want kind %v", err, kind)
			}
			if got := c.requestedEffort(); got != pending {
				t.Fatalf("pending effort = %q, want %q", got, pending)
			}
		})
	}
}
