package changes

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/testkit"
)

func TestCaptureCommit(t *testing.T) {
	root := seedRepo(t, map[string]string{"a.txt": "a\n", "gone.txt": "g\n"})
	base := snapshot(t, root, "").SHA
	wt := prepare(t, root, base, WorktreeConfig{})
	if result := capture(t, wt); result.Changed || len(result.Patch) != 0 {
		t.Fatalf("unchanged = %+v", result)
	}
	put(t, wt.Dir, "a.txt", "committed\n")
	testkit.Git(t, "-C", wt.Dir, "commit", "-q", "-am", "agent")
	put(t, wt.Dir, "new.bin", "a\x00b")
	if err := os.Remove(filepath.Join(wt.Dir, "gone.txt")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_WORK_TREE", root)
	t.Setenv("GIT_DIR", filepath.Join(root, ".git"))
	result := capture(t, wt)
	if !result.Changed || result.Blocked != "" || !bytes.Contains(result.Patch, []byte("+committed")) || !bytes.Contains(result.Patch, []byte("GIT binary patch")) {
		t.Fatalf("capture = %+v", result)
	}
	if got := strings.TrimSpace(testkit.Git(t, "rev-parse", result.CommitSHA+"^", result.CommitSHA+"^{tree}")); got != base+"\n"+result.TreeSHA {
		t.Fatalf("parent/tree = %s", got)
	}
	if read(t, "a.txt") != "a\n" {
		t.Fatal("main tree changed")
	}
}

func TestCaptureDetectsNestedReposAndSubmodules(t *testing.T) {
	source := seedRepo(t, map[string]string{"lib.txt": "lib\n"})
	root := seedRepo(t, map[string]string{"a.txt": "a\n"})
	testkit.Git(t, "-c", "protocol.file.allow=always", "submodule", "add", "-q", source, "lib")
	testkit.Git(t, "commit", "-q", "-m", "submodule")
	base := snapshot(t, root, "").SHA
	update := []string{"-c", "protocol.file.allow=always", "submodule", "update", "--init", "-q"}

	nested := prepare(t, root, base, WorktreeConfig{})
	testkit.Git(t, "init", "-q", filepath.Join(nested.Dir, "nested"))
	put(t, nested.Dir, "nested/file", "x\n")
	if result := capture(t, nested); result.Blocked == "" || !result.Changed {
		t.Fatalf("commitless = %+v", result)
	}
	testkit.Git(t, "-C", filepath.Join(nested.Dir, "nested"), "add", "file")
	testkit.Git(t, "-C", filepath.Join(nested.Dir, "nested"), "commit", "-q", "-m", "n")
	if result := capture(t, nested); !strings.Contains(result.Blocked, "nested") || !result.Changed {
		t.Fatalf("nested = %+v", result)
	}

	empty := prepare(t, root, base, WorktreeConfig{})
	put(t, empty.Dir, "lib/stray.txt", "stray\n")
	if result := capture(t, empty); !strings.Contains(result.Blocked, "lib") {
		t.Fatalf("uninitialized = %+v", result)
	}

	initialized := prepare(t, root, base, WorktreeConfig{})
	testkit.Git(t, append([]string{"-C", initialized.Dir}, update...)...)
	if result := capture(t, initialized); result.Blocked != "" || result.Changed {
		t.Fatalf("clean submodule = %+v", result)
	}
	put(t, initialized.Dir, "lib/lib.txt", "edited\n")
	if result := capture(t, initialized); !strings.Contains(result.Blocked, "lib") {
		t.Fatalf("dirty submodule = %+v", result)
	}
}
