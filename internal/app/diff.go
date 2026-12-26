package app

import (
	"context"
	"errors"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/tui"
)

const noRepositoryBase = "Not a Git repository: base branch unavailable."

func describe(diff string, err error) string {
	if errors.Is(err, changes.ErrOutsideRepository) {
		return "Not a Git repository: diff unavailable."
	}
	if err != nil {
		return "Diff unavailable: " + err.Error()
	}
	if diff == "" {
		return "No changes."
	}
	return diff
}

func (a *app) baseCommand(ctx context.Context, branch string) error {
	a.syncBranch(ctx)
	switch branch {
	case "":
		return a.showBase(ctx)
	case "-":
		return a.resetBase(ctx)
	}
	_, err := changes.ValidateBase(ctx, branch)
	switch {
	case errors.Is(err, changes.ErrOutsideRepository):
		a.system(noRepositoryBase)
	case errors.Is(err, changes.ErrInvalidBase):
		a.system(baseProblem(err))
	case err != nil:
		return err
	default:
		if err := a.store.SaveBaseBranch(branch); err != nil {
			return err
		}
		a.system("Base set · " + branch)
	}
	return nil
}

func (a *app) showBase(ctx context.Context) error {
	override, err := a.store.BaseBranch()
	if err != nil {
		return err
	}
	base, err := changes.ResolveBase(ctx, override)
	switch {
	case errors.Is(err, changes.ErrOutsideRepository):
		a.system(noRepositoryBase)
	case errors.Is(err, changes.ErrNoBase), errors.Is(err, changes.ErrInvalidBase):
		a.system(baseProblem(err))
	case err != nil:
		return err
	case base.Unborn && override != "":
		a.system("Base · " + override + " (override) · no commits yet, /diff shows the initial files")
	case base.Unborn:
		a.system("No commits yet: /diff shows the initial files.")
	case base.Override:
		a.system("Base · " + base.Name + " (override)")
	default:
		a.system("Base · " + base.Name + " (auto-detected)")
	}
	return nil
}

func (a *app) resetBase(ctx context.Context) error {
	if err := a.store.SaveBaseBranch(""); err != nil {
		return err
	}
	base, err := changes.ResolveBase(ctx, "")
	switch {
	case errors.Is(err, changes.ErrOutsideRepository):
		a.system(noRepositoryBase)
	case errors.Is(err, changes.ErrNoBase):
		a.system("Base override cleared. " + baseProblem(err))
	case err != nil:
		return err
	case base.Unborn:
		a.system("Base override cleared.")
	default:
		a.system("Base override cleared · " + base.Name + " (auto-detected)")
	}
	return nil
}

func baseProblem(err error) string {
	hint := "Set one with /base <branch>."
	if errors.Is(err, changes.ErrInvalidBase) {
		hint = "Use /base <branch>, or /base - to reset it."
	}
	return "Base unavailable: " + err.Error() + ". " + hint
}

func (a *app) diffCommand(ctx context.Context) error {
	a.syncBranch(ctx)
	override, err := a.store.BaseBranch()
	if err != nil {
		return err
	}
	base, err := changes.ResolveBase(ctx, override)
	switch {
	case errors.Is(err, changes.ErrOutsideRepository):
		a.system(describe("", err))
		return nil
	case errors.Is(err, changes.ErrNoBase), errors.Is(err, changes.ErrInvalidBase):
		a.system(baseProblem(err))
		return nil
	case err != nil:
		return err
	}
	title := "Changes · initial files"
	if !base.Unborn {
		title = "Changes · " + changes.Branch(ctx) + " vs " + base.Name
	}
	if a.ui.OpenDiff == nil {
		patch, err := changes.BranchPatch(ctx, base)
		if err != nil {
			return err
		}
		a.diff(title, describe(patch, nil))
		return nil
	}
	return a.showDiffViewer(ctx, title, base)
}

func (a *app) showDiffViewer(ctx context.Context, title string, base changes.BaseInfo) error {
	files, err := changes.ListChanges(ctx, base)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		a.system(describe("", nil))
		return nil
	}
	entries := make([]tui.DiffFileEntry, len(files))
	byPath := make(map[string]changes.ChangedFile, len(files))
	for i, file := range files {
		byPath[file.Path] = file
		entries[i] = tui.DiffFileEntry{Path: file.Path, OldPath: file.OldPath, Status: string(file.Status), Added: file.Added, Removed: file.Removed, Binary: file.Binary, Note: file.Note}
	}
	a.ui.ShowDiff(ctx, tui.DiffViewer{Title: title, Files: entries, Load: func(entry tui.DiffFileEntry) (tui.DiffFileContent, error) {
		c, err := changes.CompareFile(ctx, base, byPath[entry.Path])
		if err != nil {
			return tui.DiffFileContent{}, err
		}
		hunks := make([]tui.DiffHunk, len(c.Hunks))
		for i, h := range c.Hunks {
			hunks[i] = tui.DiffHunk(h)
		}
		return tui.DiffFileContent{Path: c.Path, OldPath: c.OldPath, Status: string(c.Status), OldLines: c.OldLines, NewLines: c.NewLines, Hunks: hunks, Binary: c.Binary, Note: c.Note}, nil
	}})
	return nil
}
