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
	"sync/atomic"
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
	reply := sent(t, a, `{"id":"p1","method":"session/request_permission","params":{"sessionId":"native-session","toolCall":{"title":"relay_abc/list_models"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}}`)
	if !prompted {
		t.Fatal("ACP permission prompt was bypassed without user approval")
	}
	if reply != `{"id":"p1","jsonrpc":"2.0","result":{"outcome":{"optionId":"no","outcome":"selected"}}}`+"\n" {
		t.Fatalf("unexpected permission reply: %q", reply)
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

func TestAgyPermissionStaysInItsTurn(t *testing.T) {
	start := func(t *testing.T, mode string, host harnesstest.Host) *agent {
		t.Helper()
		command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
			return cmd
		}
		agy, err := open(t.Context(), command, harness.Options{Host: host}, "chosen", "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(agy.Close)
		return agy
	}

	t.Run("pending when the prompt is answered", func(t *testing.T) {
		var current atomic.Int64
		current.Store(1)
		entered, release, decided := make(chan struct{}), make(chan struct{}), make(chan int64, 1)
		agy := start(t, "pending-permission", harnesstest.Host{OnApprove: func(harness.Permission) bool {
			close(entered)
			<-release
			decided <- current.Load()
			return false
		}})
		turn := make(chan error, 1)
		go func() {
			_, err := agy.Turn(t.Context(), "first")
			turn <- err
		}()
		<-entered
		select {
		case err := <-turn:
			turn <- err
			current.Store(2)
		case <-time.After(200 * time.Millisecond):
		}
		close(release)
		if err := <-turn; err != nil {
			t.Fatal(err)
		}
		if got := <-decided; got != 1 {
			t.Fatalf("permission from turn 1 was decided under turn %d", got)
		}
	})

	t.Run("requested after the prompt is answered", func(t *testing.T) {
		var asked atomic.Bool
		answered := make(chan struct{})
		var once sync.Once
		agy := start(t, "late-permission", harnesstest.Host{
			OnApprove: func(harness.Permission) bool {
				asked.Store(true)
				return true
			},
			OnProgress: func(string) { once.Do(func() { close(answered) }) },
		})
		if _, err := agy.Turn(t.Context(), "first"); err != nil {
			t.Fatal(err)
		}
		if err := agy.Send(map[string]any{"method": "test/noise"}); err != nil {
			t.Fatal(err)
		}
		<-answered
		if _, err := agy.Turn(t.Context(), "second"); err != nil {
			t.Fatal(err)
		}
		if asked.Load() {
			t.Fatal("permission requested between turns reached the host")
		}
	})
}

func TestAgyDeadProcessDoesNotWaitForPermission(t *testing.T) {
	for _, test := range []struct {
		name, scenario string
		cancel         bool
	}{
		{name: "CLI exits", scenario: "permission-exit"},
		{name: "CLI exits on cancellation", scenario: "close-waits-permission", cancel: true},
		{name: "grace ends a stuck CLI", scenario: "permission-stuck", cancel: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			command := func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
				cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
				cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+test.scenario)
				return cmd
			}
			entered, release := make(chan struct{}), make(chan struct{})
			agy, err := open(t.Context(), command, harness.Options{Host: harnesstest.Host{OnApprove: func(harness.Permission) bool {
				close(entered)
				<-release
				return false
			}}}, "chosen", "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(agy.Close)
			t.Cleanup(func() { close(release) })
			if test.scenario == "permission-stuck" {
				agy.grace = 200 * time.Millisecond
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			turn := make(chan error, 1)
			go func() {
				_, err := agy.Turn(ctx, "hello")
				turn <- err
			}()
			<-entered
			if test.cancel {
				cancel()
			}
			select {
			case err := <-turn:
				if test.cancel && !errors.Is(err, context.Canceled) {
					t.Fatalf("turn = %v, want cancellation", err)
				}
				if !test.cancel && (err == nil || !strings.Contains(err.Error(), "closed its output")) {
					t.Fatalf("turn = %v, want the process failure", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("turn waited for a permission of a dead process")
			}
		})
	}
}

func TestAgyReadOnly(t *testing.T) {
	var args []string
	var scenario string
	command := func(ctx context.Context, _ string, given ...string) *exec.Cmd {
		args = given
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
		cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+scenario)
		return cmd
	}
	t.Setenv("RELAY_TEST_GUARD", "1")
	for _, mode := range []harness.Mode{harness.ModeAsk, harness.ModeAuto, harness.ModeYolo} {
		scenario = "mode:default"
		if mode == harness.ModeAuto {
			scenario = "mode:auto"
		}
		agy, err := open(t.Context(), command, harness.Options{Mode: mode, ReadOnly: true, WorkDir: t.TempDir()}, "chosen", "")
		if err != nil {
			t.Fatal(mode, err)
		}
		if !reflect.DeepEqual(args, []string{"acp", "--sandbox"}) {
			t.Fatalf("%s arguments = %q", mode, args)
		}
		if mode != harness.ModeYolo {
			if _, err := agy.Turn(t.Context(), "hello"); err != nil {
				t.Fatal(mode, err)
			}
		} else if err := agy.SetMode(t.Context(), harness.ModeAsk); !errors.Is(err, harness.ErrLiveModeUnsupported) {
			t.Fatalf("live mode change = %v", err)
		}
		agy.Close()
	}

	asked := 0
	readOnly := func(mode harness.Mode) *agent {
		return &agent{id: "s", options: harness.Options{Mode: mode, ReadOnly: true, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool { asked++; return true }}}}
	}
	check := func(mode harness.Mode, kind, allow, option, want string, wantAsked int) {
		t.Helper()
		asked = 0
		reply := sent(t, readOnly(mode), `{"id":1,"method":"session/request_permission","params":{"sessionId":"s","toolCall":{"kind":"`+kind+`"},"options":[{"optionId":"`+option+`","kind":"`+allow+`"},{"optionId":"no","kind":"reject_once"}]}}`)
		if asked != wantAsked || reply != `{"id":1,"jsonrpc":"2.0","result":{"outcome":{"optionId":"`+want+`","outcome":"selected"}}}`+"\n" {
			t.Fatalf("%s %s %s reply = %q, asked = %d", mode, kind, allow, reply, asked)
		}
	}
	for _, mode := range []harness.Mode{harness.ModeAsk, harness.ModeAuto, harness.ModeYolo} {
		for _, kind := range []string{"edit", "delete", "move"} {
			check(mode, kind, "allow_once", "yes", "no", 0)
		}
		wantAsked := 1
		if mode == harness.ModeYolo {
			wantAsked = 0
		}
		for _, kind := range []string{"read", "search", "execute", "other"} {
			check(mode, kind, "allow_once", "yes", "yes", wantAsked)
		}
	}
	check(harness.ModeYolo, "execute", "allow_always", "forever", "forever", 1)

	asked = 0
	for _, stale := range []struct {
		session string
		late    bool
	}{{session: "s", late: true}, {session: "other"}} {
		reply := readOnly(harness.ModeYolo).reply(acpFrame{Method: "session/request_permission", Params: json.RawMessage(`{"sessionId":"` + stale.session + `","toolCall":{"kind":"execute"},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}`)}, stale.late)
		if want := map[string]any{"outcome": map[string]string{"outcome": "selected", "optionId": "no"}}; asked != 0 || !reflect.DeepEqual(reply["result"], want) {
			t.Fatalf("%+v reply = %v, asked = %d", stale, reply["result"], asked)
		}
	}

	call := json.RawMessage(`{"kind":"execute","rawInput":{"CommandLine":"go test","Cwd":"/repo/pkg"}}`)
	if got := toolRequest(call, "/repo").Grant; got != "Antigravity\x00pkg\x00go test" {
		t.Fatalf("grant = %q", got)
	}
}

func TestAgyPermanentApprovalNeedsConsent(t *testing.T) {
	asked := false
	a := &agent{id: "s", options: harness.Options{Mode: harness.ModeYolo, Host: harnesstest.Host{OnApprove: func(harness.Permission) bool { asked = true; return false }}}}
	if reply := sent(t, a, `{"id":1,"method":"session/request_permission","params":{"sessionId":"s","toolCall":{},"options":[{"optionId":"forever","kind":"allow_always"},{"optionId":"no","kind":"reject_once"}]}}`); !asked || reply != `{"id":1,"jsonrpc":"2.0","result":{"outcome":{"optionId":"no","outcome":"selected"}}}`+"\n" {
		t.Fatalf("permanent approval = %q, asked = %t", reply, asked)
	}
}

func TestApprovals(t *testing.T) {
	harnesstest.CheckApproval(t, `"optionId":"yes"`, `"optionId":"no"`, func(t *testing.T, options harness.Options) string {
		a := &agent{id: "s", options: options}
		return sent(t, a, `{"id":1,"method":"session/request_permission","params":{"sessionId":"s","toolCall":{"kind":"execute","rawInput":{"CommandLine":"echo hidden"}},"options":[{"optionId":"yes","kind":"allow_once"},{"optionId":"no","kind":"reject_once"}]}}`)
	})
}
