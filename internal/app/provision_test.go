package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestWorktreeSetupApproval(t *testing.T) {
	for _, mode := range []harness.Mode{harness.ModeAsk, harness.ModeAuto} {
		t.Run(string(mode), func(t *testing.T) {
			var mu sync.Mutex
			launched := 0
			batch := []string{"a", "b"}
			r := writerApp(t, func(context.Context, harness.Options, string) (string, error) {
				mu.Lock()
				defer mu.Unlock()
				launched++
				return "done", nil
			}, batch, batch, batch, batch, batch)
			r.modes.current = mode
			log := filepath.Join(t.TempDir(), "setup.log")
			configure := func(word string) {
				if err := os.MkdirAll(".relay", 0700); err != nil {
					t.Fatal(err)
				}
				config, err := json.Marshal(map[string]string{"setup": "echo " + word + `>> "` + log + `"`})
				if err != nil {
					t.Fatal(err)
				}
				if err := put(".relay", "worktree.json", string(config)); err != nil {
					t.Fatal(err)
				}
			}
			runs := func() int {
				data, _ := os.ReadFile(log)
				return len(strings.Fields(string(data)))
			}
			var replies []string
			prompts := 0
			r.prompter.ask = func(p tui.Prompt) string {
				if p.Action != "run worktree setup" || !p.Session {
					t.Errorf("prompt = %+v", p)
				}
				prompts++
				reply := replies[0]
				replies = replies[1:]
				return reply
			}
			configure("one")
			replies = []string{"n"}
			r.run(t, "denied")
			if prompts != 1 || launched != 0 || runs() != 0 || r.job(t, "a").State != session.StateFailed {
				t.Fatalf("prompts=%d launched=%d jobs=%+v", prompts, launched, r.conversation.history.Jobs)
			}
			r.expectWorktrees(t, 0)
			for _, task := range batch {
				denied := r.job(t, task).Denied
				looked, err := r.coord.Lookup(r.job(t, task).ID)
				if err != nil || len(denied) != 1 || !strings.HasPrefix(denied[0], "run worktree setup: ") || !slices.Equal(looked.Denied, denied) {
					t.Fatal(denied, looked.Denied, err)
				}
			}
			replies = []string{"s"}
			r.run(t, "granted")
			r.run(t, "remembered")
			if prompts != 2 || launched != 4 || runs() != 4 {
				t.Fatalf("prompts=%d launched=%d runs=%d\n%s", prompts, launched, runs(), r.log())
			}
			configure("two")
			replies = []string{"n"}
			r.run(t, "changed")
			if prompts != 3 || launched != 4 {
				t.Fatalf("changed config kept the grant: prompts=%d launched=%d", prompts, launched)
			}
			r.modes.current = harness.ModeYolo
			r.run(t, "yolo")
			if prompts != 3 || launched != 6 || runs() != 6 {
				t.Fatalf("prompts=%d launched=%d runs=%d", prompts, launched, runs())
			}
			r.expectWorktrees(t, 0)
		})
	}
}

func TestWorktreeSetupFailure(t *testing.T) {
	var launched atomic.Int32
	r := writerApp(t, func(context.Context, harness.Options, string) (string, error) {
		launched.Add(1)
		return "done", nil
	}, []string{"a", "b"})
	r.modes.current = harness.ModeYolo
	commitFiles(t, map[string]string{".relay/worktree.json": `{"setup":"echo setup-broke > partial.txt && echo setup-output && exit 3"}`})
	r.run(t, "write")
	for _, task := range []string{"a", "b"} {
		job := r.job(t, task)
		if job.State != session.StateFailed || !strings.Contains(job.Error, "setup-output") || job.WorktreePath != "" {
			t.Fatalf("job = %+v\n%s", job, r.log())
		}
		r.expectPatch(t, job, "setup-broke")
	}
	if _, err := os.Lstat("partial.txt"); launched.Load() != 0 || !errors.Is(err, os.ErrNotExist) {
		t.Fatal(launched.Load(), err)
	}
	r.expectWorktrees(t, 0)
}
