package agy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
)

func TestAgyPermissionPreservedForRelayToolTitle(t *testing.T) {
	a := &agent{id: "native-session"}
	prompted := false
	a.options.Host = harnesstest.Host{OnApprove: func(harness.Permission) bool {
		prompted = true
		return false
	}}
	params := json.RawMessage(`{"sessionId":"native-session","toolCall":{"title":"relay_abc/list_models"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)
	reply := encodeReply(t, a.reply(acpFrame{ID: json.RawMessage(`"p1"`), Method: "session/request_permission", Params: params}))
	if !prompted {
		t.Fatal("ACP permission prompt was bypassed without user approval")
	}
	if !strings.Contains(reply, `"optionId":"no"`) {
		t.Fatalf("unexpected permission reply: %s", reply)
	}
}

func TestAgyRequestIsReadable(t *testing.T) {
	for call, want := range map[string]harness.Permission{
		`{"name":"run_command","kind":"execute","title":"go test","rawInput":{"CommandLine":"go test ./...","NotificationTimeoutSeconds":60,"WaitMsBeforeAsync":500,"toolSummary":"tests"}}`: {Action: "run a command", Detail: "go test ./...", Grant: "Antigravity\x00\x00go test ./..."},
		`{"kind":"edit","title":"Edit","locations":[{"path":"/C:/p/a.go"}],"rawInput":{"Path":"C:/p/a.go","Content":"x"}}`:                                                                   {Action: "edit files", Detail: "C:/p/a.go", Paths: []string{"C:/p/a.go"}},
		`{"kind":"other","title":"publish"}`: {Action: "use the tool publish", Detail: "{\n  \"kind\": \"other\",\n  \"title\": \"publish\"\n}"},
	} {
		if got := toolRequest(json.RawMessage(call), ""); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %+v", call, got)
		}
	}
}

func TestAgyMalformedPermissionAndCloseWaits(t *testing.T) {
	start := func(scenario string, opts harness.Options) *agent {
		t.Helper()
		command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+scenario)
			return cmd
		}
		agy, err := open(t.Context(), command, opts, "chosen", "")
		if err != nil {
			t.Fatal(err)
		}
		return agy
	}

	t.Run("malformed permission returns -32602 instead of hanging", func(t *testing.T) {
		agy := start("malformed-permission", harness.Options{})
		defer agy.Close()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		_, err := agy.Turn(ctx, "hello")
		if err == nil || !strings.Contains(err.Error(), "Invalid Antigravity permission request") {
			t.Fatalf("turn err = %v, want invalid permission request error", err)
		}
	})

	t.Run("close waits for in-flight permission handler", func(t *testing.T) {
		entered := make(chan struct{})
		release := make(chan struct{})
		agy := start("close-waits-permission", harness.Options{
			Host: harnesstest.Host{OnApprove: func(harness.Permission) bool {
				close(entered)
				<-release
				return false
			}},
		})
		turnDone := make(chan error, 1)
		go func() {
			_, err := agy.Turn(t.Context(), "hello")
			turnDone <- err
		}()
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("permission handler was not entered")
		}
		closed := make(chan struct{})
		go func() {
			agy.Close()
			close(closed)
		}()
		select {
		case <-closed:
			t.Fatal("Close returned while permission handler was still running")
		case <-time.After(50 * time.Millisecond):
		}
		close(release)
		select {
		case <-closed:
		case <-time.After(5 * time.Second):
			t.Fatal("Close did not return after permission handler finished")
		}
		<-turnDone
	})
}

func TestAgyReadOnly(t *testing.T) {
	var args []string
	command := func(ctx context.Context, _ string, given ...string) *exec.Cmd {
		args = given
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
		cmd.Env = append(os.Environ(), "RELAY_TEST_AGY=mode:default")
		return cmd
	}
	for _, mode := range []harness.Mode{harness.ModeAsk, harness.ModeYolo} {
		if mode == harness.ModeAsk {
			t.Setenv("RELAY_TEST_GUARD", "1")
		}
		agy, err := open(t.Context(), command, harness.Options{Mode: mode, ReadOnly: true, WorkDir: t.TempDir()}, "chosen", "")
		if err != nil {
			t.Fatal(mode, err)
		}
		if !reflect.DeepEqual(args, []string{"acp", "--sandbox"}) {
			t.Fatalf("%s arguments = %q", mode, args)
		}
		if mode == harness.ModeAsk {
			if _, err := agy.Turn(t.Context(), "hello"); err != nil {
				t.Fatal(err)
			}
		} else if err := agy.SetMode(t.Context(), harness.ModeAsk); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("live mode change = %v", err)
		}
		agy.Close()
	}

	for _, kind := range []string{"edit", "delete", "move"} {
		a := &agent{id: "s", options: harness.Options{Mode: harness.ModeYolo, ReadOnly: true, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool { return true }}}}
		params := json.RawMessage(`{"sessionId":"s","toolCall":{"kind":"` + kind + `"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)
		if reply := encodeReply(t, a.reply(acpFrame{ID: json.RawMessage(`1`), Method: "session/request_permission", Params: params})); !strings.Contains(reply, `"optionId":"no"`) {
			t.Fatalf("%s reply = %s", kind, reply)
		}
	}

	for _, kind := range []string{"execute", "other"} {
		asked := 0
		a := &agent{id: "s", options: harness.Options{Mode: harness.ModeYolo, ReadOnly: true, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool { asked++; return false }}}}
		params := json.RawMessage(`{"sessionId":"s","toolCall":{"kind":"` + kind + `"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)
		if reply := encodeReply(t, a.reply(acpFrame{ID: json.RawMessage(`1`), Method: "session/request_permission", Params: params})); asked != 1 || !strings.Contains(reply, `"optionId":"no"`) {
			t.Fatalf("%s reply = %s, asked = %d", kind, reply, asked)
		}
	}

	call := json.RawMessage(`{"kind":"execute","rawInput":{"CommandLine":"go test","Cwd":"/repo/pkg"}}`)
	if got := toolRequest(call, "/repo").Grant; got != "Antigravity\x00pkg\x00go test" {
		t.Fatalf("grant = %q", got)
	}
}

func TestApprovals(t *testing.T) {
	harnesstest.CheckApproval(t, `"optionId":"yes"`, `"optionId":"no"`, func(t *testing.T, options harness.Options) string {
		a := &agent{id: "s", options: options}
		return encodeReply(t, a.reply(acpFrame{ID: json.RawMessage(`1`), Method: "session/request_permission", Params: json.RawMessage(`{"sessionId":"s","toolCall":{"kind":"execute","rawInput":{"CommandLine":"echo hidden"}},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)}))
	})
}
