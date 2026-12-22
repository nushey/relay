package harness

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestAgentConformance(t *testing.T) {
	agyCmd := func(t *testing.T, mode string) func(context.Context, string, ...string) *exec.Cmd {
		return func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAgyProcess$")
			cmd.Env = append(os.Environ(), "RELAY_TEST_AGY="+mode)
			return cmd
		}
	}

	adapters := []struct {
		name               string
		prompt             string
		secret             string
		expectRedactedCall bool
		expectRedactedProg bool
		happy              func(t *testing.T, opts Options) (Agent, error)
		quota              func(t *testing.T, opts Options) (Agent, error)
		missing            func(t *testing.T) (Agent, error)
		modeReject         func(t *testing.T) (Agent, error)
		cancel             func(t *testing.T) (Agent, error)
		redactErr          func(t *testing.T, opts Options) (Agent, error)
	}{
		{
			name:               "codex",
			prompt:             "delegate",
			secret:             "bridge-secret",
			expectRedactedCall: true,
			happy: func(t *testing.T, opts Options) (Agent, error) {
				return startCodexTest(t, "chatgpt", opts)
			},
			quota: func(t *testing.T, opts Options) (Agent, error) {
				return startCodexTest(t, "quota", opts)
			},
			missing: func(t *testing.T) (Agent, error) {
				c, err := startCodexTest(t, "missing", Options{})
				if err != nil {
					return nil, err
				}
				return c, nil
			},
			modeReject: func(t *testing.T) (Agent, error) {
				cmd, program := codexTestCommand(t, "permissive")
				c, err := openCodex(t.Context(), cmd, Options{Mode: ModeAsk, Executable: program, Endpoint: "bridge-endpoint", Secret: "bridge-secret"}, "requested-model", "")
				if err != nil {
					return nil, err
				}
				return c, nil
			},
			cancel: func(t *testing.T) (Agent, error) {
				return startCodexTest(t, "cancel", Options{})
			},
			redactErr: func(t *testing.T, opts Options) (Agent, error) {
				return startCodexTest(t, "exit", opts)
			},
		},
		{
			name:               "claude",
			prompt:             "delegate",
			secret:             "test-secret",
			expectRedactedProg: true,
			happy: func(t *testing.T, opts Options) (Agent, error) {
				return startClaude(t.Context(), fakeClaude(t, "deny"), opts, "detected-provider-model", "")
			},
			quota: func(t *testing.T, opts Options) (Agent, error) {
				return startClaude(t.Context(), fakeClaude(t, "quota"), opts, "detected-provider-model", "")
			},
			missing: func(t *testing.T) (Agent, error) {
				c, err := startClaude(t.Context(), fakeClaude(t, "orchestrator"), Options{}, "", "missing-id")
				if err != nil {
					return nil, err
				}
				return c, nil
			},
			modeReject: func(t *testing.T) (Agent, error) {
				t.Setenv("RELAY_TEST_MODE", "bypassPermissions")
				c, err := startClaude(t.Context(), fakeClaude(t, "orchestrator"), Options{Mode: ModeAsk}, "", "")
				if err != nil {
					return nil, err
				}
				return c, nil
			},
			cancel: func(t *testing.T) (Agent, error) {
				listener, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = listener.Close() })
				t.Setenv("RELAY_TEST_DIAL", listener.Addr().String())
				return startClaude(t.Context(), fakeClaude(t, "hang"), Options{}, "", "")
			},
			redactErr: func(t *testing.T, opts Options) (Agent, error) {
				return startClaude(t.Context(), fakeClaude(t, "failed-secret-result"), opts, "", "")
			},
		},
		{
			name:               "agy",
			prompt:             "hello",
			secret:             "sensitive",
			expectRedactedCall: true,
			happy: func(t *testing.T, opts Options) (Agent, error) {
				opts.Executable, opts.Endpoint = "relay", "localhost:8080"
				return startAgy(t.Context(), agyCmd(t, "orchestrator"), opts, "chosen", "")
			},
			quota: func(t *testing.T, opts Options) (Agent, error) {
				return startAgy(t.Context(), agyCmd(t, "quota"), opts, "chosen", "")
			},
			missing: func(t *testing.T) (Agent, error) {
				a, err := startAgy(t.Context(), agyCmd(t, "missing"), Options{}, "chosen", "missing-session")
				if err != nil {
					return nil, err
				}
				return a, nil
			},
			modeReject: func(t *testing.T) (Agent, error) {
				a, err := startAgy(t.Context(), agyCmd(t, "worker"), Options{Mode: ModeAuto}, "chosen", "")
				if err != nil {
					return nil, err
				}
				return a, nil
			},
			cancel: func(t *testing.T) (Agent, error) {
				return startAgy(t.Context(), agyCmd(t, "cancel"), Options{}, "chosen", "")
			},
			redactErr: func(t *testing.T, opts Options) (Agent, error) {
				return startAgy(t.Context(), agyCmd(t, "exit"), opts, "chosen", "")
			},
		},
	}

	for _, adapter := range adapters {
		t.Run(adapter.name, func(t *testing.T) {
			t.Run("lifecycle model and permission", func(t *testing.T) {
				var approved, leaked, sawRedacted bool
				opts := Options{
					Secret: adapter.secret,
					Approve: func(p Permission) bool {
						approved = true
						if strings.Contains(p.Action, adapter.secret) || strings.Contains(p.Detail, adapter.secret) {
							leaked = true
						}
						if strings.Contains(p.Action, "[redacted]") || strings.Contains(p.Detail, "[redacted]") {
							sawRedacted = true
						}
						return adapter.name == "agy"
					},
					Progress: func(msg string) {
						if strings.Contains(msg, adapter.secret) {
							leaked = true
						}
						if strings.Contains(msg, "[redacted]") {
							sawRedacted = true
						}
					},
				}
				agent, err := adapter.happy(t, opts)
				if err != nil {
					t.Fatal(err)
				}
				if !agent.Alive() {
					t.Fatal("agent reported dead immediately after open")
				}
				if _, ok := agent.(ModeSetter); !ok {
					t.Fatalf("%s does not implement ModeSetter", adapter.name)
				}
				if agent.ID() == "" {
					t.Fatal("agent returned empty ID")
				}
				if _, err := agent.Turn(t.Context(), adapter.prompt); err != nil {
					agent.Close()
					t.Fatal(err)
				}
				if agent.Model() == "" {
					agent.Close()
					t.Fatal("agent returned empty Model after turn")
				}
				if !approved {
					agent.Close()
					t.Fatal("permission callback was not invoked")
				}
				if leaked || (adapter.expectRedactedCall && !sawRedacted) {
					agent.Close()
					t.Fatalf("redaction check failed: leaked=%v sawRedacted=%v", leaked, sawRedacted)
				}
				agent.Close()
				if agent.Alive() {
					t.Fatal("agent reported alive after Close")
				}
			})

			t.Run("quota error", func(t *testing.T) {
				agent, err := adapter.quota(t, Options{Secret: adapter.secret})
				if err != nil {
					t.Fatal(err)
				}
				defer agent.Close()
				_, err = agent.Turn(t.Context(), adapter.prompt)
				var hErr *Error
				if !errors.Is(err, ErrQuota) || !Quota(err) || !errors.As(err, &hErr) || hErr.Harness != adapter.name || hErr.Kind != KindQuota {
					t.Fatalf("quota turn error = %v", err)
				}
			})

			t.Run("missing session", func(t *testing.T) {
				agent, err := adapter.missing(t)
				if agent != nil {
					agent.Close()
				}
				if !errors.Is(err, ErrSessionNotFound) {
					t.Fatalf("missing session error = %v", err)
				}
			})

			t.Run("mode rejection", func(t *testing.T) {
				agent, err := adapter.modeReject(t)
				if err == nil {
					defer agent.Close()
					_, err = agent.Turn(t.Context(), "hello")
				}
				if !errors.Is(err, ErrModeRejected) {
					t.Fatalf("mode rejection error = %v", err)
				}
			})

			t.Run("mid-turn cancel", func(t *testing.T) {
				agent, err := adapter.cancel(t)
				if err != nil {
					t.Fatal(err)
				}
				defer agent.Close()
				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(100*time.Millisecond, cancel)
				if _, err := agent.Turn(ctx, adapter.prompt); !errors.Is(err, context.Canceled) {
					t.Fatalf("cancelled turn error = %v", err)
				}
			})

			t.Run("secret redaction in error", func(t *testing.T) {
				var leaked, sawProgRedacted bool
				agent, err := adapter.redactErr(t, Options{
					Secret: adapter.secret,
					Progress: func(msg string) {
						if strings.Contains(msg, adapter.secret) {
							leaked = true
						}
						if strings.Contains(msg, "[redacted]") {
							sawProgRedacted = true
						}
					},
				})
				if err != nil {
					t.Fatal(err)
				}
				defer agent.Close()
				_, err = agent.Turn(t.Context(), adapter.prompt)
				if err == nil || strings.Contains(err.Error(), adapter.secret) || !strings.Contains(err.Error(), "[redacted]") || leaked || (adapter.expectRedactedProg && !sawProgRedacted) {
					t.Fatalf("secret redaction check failed: error=%v progressLeaked=%v sawProgRedacted=%v", err, leaked, sawProgRedacted)
				}
			})
		})
	}
}
