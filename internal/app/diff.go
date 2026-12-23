package app

import (
	"context"
	"errors"

	"github.com/nushey/relay/internal/changes"
)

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

func recordDiff(ctx context.Context, baseHead string, headErr error) string {
	if headErr != nil {
		return describe("", headErr)
	}
	diff, diffErr := changes.DiffFrom(ctx, baseHead)
	return describe(diff, diffErr)
}

func (a *app) diffCommand(ctx context.Context, jobID string) error {
	h := a.conversation.snapshot()
	if jobID != "" {
		diff, ok := h.Diffs[jobID]
		if !ok {
			return errors.New("unknown delegation")
		}
		a.diff("Changes during delegation "+jobID, diff)
		return nil
	}
	head, err := changes.Head(ctx)
	if errors.Is(err, changes.ErrOutsideRepository) {
		a.system("Not a Git repository: diff unavailable.")
		return nil
	}
	if err != nil {
		return err
	}
	current, err := changes.DiffFrom(ctx, head)
	if err != nil {
		return err
	}
	a.diff("Current state", describe(current, nil))
	if h.TurnDiff != "" {
		a.diff("Changes during the last turn", h.TurnDiff)
	}
	return nil
}
