package integration

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/testkit"
	"github.com/nushey/relay/internal/tui"
)

func TestBranchDiffFromGitToViewerContent(t *testing.T) {
	testkit.IsolateConfig(t)
	t.Chdir(testkit.InitRepo(t))
	numbered := func(from, to int) []string {
		var lines []string
		for i := from; i <= to; i++ {
			lines = append(lines, fmt.Sprintf("line-%02d", i))
		}
		return lines
	}
	write := func(lines []string) {
		t.Helper()
		if err := os.WriteFile("a.txt", []byte(strings.Join(lines, "\n")+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	before := numbered(1, 30)
	after := slices.Concat([]string{"top"}, numbered(1, 9), numbered(11, 20), []string{"middle"}, numbered(21, 29), []string{"bottom"})
	write(before)
	testkit.Git(t, "add", ".")
	testkit.Git(t, "commit", "-m", "baseline")
	testkit.Git(t, "branch", "dev")
	write(after)

	base, err := changes.ResolveBase(t.Context(), "dev")
	if err != nil {
		t.Fatal(err)
	}
	files, err := changes.ListChanges(t.Context(), base)
	if err != nil || len(files) != 1 || files[0].Added != 3 || files[0].Removed != 2 {
		t.Fatalf("files = %+v, %v", files, err)
	}
	comparison, err := changes.CompareFile(t.Context(), base, files[0])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(comparison.OldLines, before) || !slices.Equal(comparison.NewLines, after) {
		t.Fatalf("lines = %q | %q", comparison.OldLines, comparison.NewLines)
	}
	var hunks []tui.DiffHunk
	for _, h := range comparison.Hunks {
		hunks = append(hunks, tui.DiffHunk(h))
	}
	want := []tui.DiffHunk{
		{OldStart: 1, NewStart: 1, NewCount: 1},
		{OldStart: 10, OldCount: 1, NewStart: 11},
		{OldStart: 21, NewStart: 21, NewCount: 1},
		{OldStart: 30, OldCount: 1, NewStart: 31, NewCount: 1},
	}
	if !slices.Equal(hunks, want) {
		t.Fatalf("hunks = %+v, want %+v", hunks, want)
	}

	patch, err := changes.BranchPatch(t.Context(), base)
	if err != nil {
		t.Fatal(err)
	}
	var edited []string
	for _, line := range strings.Split(patch, "\n") {
		if (strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-")) && !strings.HasPrefix(line, "+++") && !strings.HasPrefix(line, "---") {
			edited = append(edited, line)
		}
	}
	if wantEdits := []string{"+top", "-line-10", "+middle", "-line-30", "+bottom"}; !slices.Equal(edited, wantEdits) {
		t.Fatalf("patch edits = %q\n%s", edited, patch)
	}
}
