package app

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/testkit"
	"github.com/nushey/relay/internal/tui"
)

func runCommand(t *testing.T, a *app, text string) string {
	t.Helper()
	var output strings.Builder
	a.setUI(captureUI(&output))
	if handled, err := a.command(t.Context(), text); !handled || err != nil {
		t.Fatalf("%q = %v, %v", text, handled, err)
	}
	return output.String()
}

func expectOutput(t *testing.T, a *app, text string, wants ...string) {
	t.Helper()
	output := runCommand(t, a, text)
	for _, want := range wants {
		if !strings.Contains(output, want) {
			t.Fatalf("%q missing %q:\n%s", text, want, output)
		}
	}
}

func writeFile(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(name, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func openedViewers(t *testing.T, a *app) (*[]tui.DiffViewer, *strings.Builder) {
	t.Helper()
	var output strings.Builder
	var viewers []tui.DiffViewer
	ui := captureUI(&output)
	ui.OpenDiff = func(_ context.Context, v tui.DiffViewer) { viewers = append(viewers, v) }
	a.setUI(ui)
	return &viewers, &output
}

func TestBaseCommand(t *testing.T) {
	store := tempStore(t, true)
	testkit.Git(t, "branch", "dev")
	testkit.Git(t, "update-ref", "refs/remotes/origin/dev", "HEAD")
	a := fakeApp(t, store, session.History{}, nil, nil)
	expectOutput(t, a, "/base", "no base branch found", "/base <branch>")
	expectOutput(t, a, "/diff", "no base branch found", "/base <branch>")
	expectOutput(t, a, "/base missing", `"missing" is not a local or remote branch`)
	if branch, err := store.BaseBranch(); err != nil || branch != "" {
		t.Fatalf("saved after invalid base = %q, %v", branch, err)
	}
	expectOutput(t, a, "/base origin/dev", "Base set · origin/dev")
	expectOutput(t, a, "/base", "origin/dev (override)")
	expectOutput(t, a, "/base dev", "Base set · dev")

	if err := os.Mkdir("sub", 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir("sub")
	reopened, err := session.OpenStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b := fakeApp(t, reopened, session.History{}, nil, nil)
	expectOutput(t, b, "/base", "dev (override)")

	testkit.Git(t, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/dev")
	expectOutput(t, b, "/base -", "Base override cleared · origin/dev (auto-detected)")
	expectOutput(t, b, "/base", "origin/dev (auto-detected)")

	if err := reopened.SaveBaseBranch("gone"); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"/base", "/diff"} {
		expectOutput(t, b, command, "invalid base branch", "/base -")
	}
}

func TestBranchRefreshedByDiffAndBase(t *testing.T) {
	store := tempStore(t, true)
	testkit.Git(t, "branch", "dev")
	a := fakeApp(t, store, session.History{}, nil, nil)
	var output strings.Builder
	var published []string
	ui := captureUI(&output)
	ui.Status = func(s tui.Status) { published = append(published, s.Branch) }
	a.setUI(ui)
	a.refreshBranch(t.Context())
	for _, step := range []struct{ branch, command string }{
		{"before-diff", "/diff"},
		{"before-base", "/base"},
		{"before-base-set", "/base dev"},
		{"before-base-reset", "/base -"},
	} {
		testkit.Git(t, "checkout", "-b", step.branch)
		published = nil
		for range 2 {
			if handled, err := a.command(t.Context(), step.command); !handled || err != nil {
				t.Fatalf("%q = %v, %v", step.command, handled, err)
			}
		}
		if !slices.Equal(published, []string{step.branch}) {
			t.Fatalf("%q published %q, want one %q", step.command, published, step.branch)
		}
	}
}

func TestBaseAndDiffOutsideRepository(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	for _, command := range []string{"/base", "/base dev", "/base -"} {
		expectOutput(t, a, command, noRepositoryBase)
	}
	expectOutput(t, a, "/diff", "Not a Git repository: diff unavailable.")
	viewers, output := openedViewers(t, a)
	if _, err := a.command(t.Context(), "/diff"); err != nil {
		t.Fatal(err)
	}
	if len(*viewers) != 0 || !strings.Contains(output.String(), "Not a Git repository: diff unavailable.") {
		t.Fatalf("viewers = %d, %q", len(*viewers), output.String())
	}
	if branch, err := store.BaseBranch(); err != nil || branch != "" {
		t.Fatalf("saved outside repository = %q, %v", branch, err)
	}
}

func TestDiffBeforeFirstCommit(t *testing.T) {
	testkit.IsolateConfig(t)
	t.Chdir(testkit.InitRepo(t))
	store, err := session.OpenStore(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	a := fakeApp(t, store, session.History{}, nil, nil)
	writeFile(t, "first.txt", "hello\n")
	expectOutput(t, a, "/base", "No commits yet")
	expectOutput(t, a, "/diff", "Changes · initial files", "+hello")
	viewers, _ := openedViewers(t, a)
	if _, err := a.command(t.Context(), "/diff"); err != nil {
		t.Fatal(err)
	}
	if len(*viewers) != 1 || (*viewers)[0].Title != "Changes · initial files" {
		t.Fatalf("viewers = %+v", *viewers)
	}
	content, err := (*viewers)[0].Load((*viewers)[0].Files[0])
	if err != nil || !slices.Equal(content.NewLines, []string{"hello"}) || content.OldLines != nil {
		t.Fatalf("content = %+v, %v", content, err)
	}
}

func TestDiffComparesBranchWithBase(t *testing.T) {
	store := tempStore(t, true)
	testkit.Git(t, "branch", "dev")
	testkit.Git(t, "checkout", "-b", "feature")
	a := fakeApp(t, store, session.History{}, nil, nil)
	expectOutput(t, a, "/base dev", "Base set")

	viewers, output := openedViewers(t, a)
	if _, err := a.command(t.Context(), "/diff"); err != nil {
		t.Fatal(err)
	}
	if len(*viewers) != 0 || !strings.Contains(output.String(), "No changes.") {
		t.Fatalf("empty /diff = %d, %q", len(*viewers), output.String())
	}

	writeFile(t, "base.txt", "base\nadded\n")
	testkit.Git(t, "commit", "-am", "feature commit")
	writeFile(t, "untracked.txt", "new\n")
	expectOutput(t, a, "/diff", "Changes · feature vs dev", "+added", "+new")

	viewers, _ = openedViewers(t, a)
	if handled, err := a.command(t.Context(), "/diff ignored"); !handled || err != nil || len(*viewers) != 1 {
		t.Fatalf("/diff = %v, %v, %d", handled, err, len(*viewers))
	}
	viewer := (*viewers)[0]
	want := []tui.DiffFileEntry{
		{Path: "base.txt", Status: "M", Added: 1},
		{Path: "untracked.txt", Status: "A", Added: 1},
	}
	if viewer.Title != "Changes · feature vs dev" || !slices.Equal(viewer.Files, want) {
		t.Fatalf("viewer = %q %+v", viewer.Title, viewer.Files)
	}
	content, err := viewer.Load(viewer.Files[0])
	if err != nil || !slices.Equal(content.OldLines, []string{"base"}) || !slices.Equal(content.NewLines, []string{"base", "added"}) || !slices.Equal(content.Hunks, []tui.DiffHunk{{OldStart: 2, NewStart: 2, NewCount: 1}}) {
		t.Fatalf("content = %+v, %v", content, err)
	}
	content, err = viewer.Load(viewer.Files[1])
	if err != nil || !slices.Equal(content.NewLines, []string{"new"}) {
		t.Fatalf("untracked content = %+v, %v", content, err)
	}
}
