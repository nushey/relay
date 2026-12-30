package app

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"

	"github.com/nushey/relay/internal/changes"
	"github.com/nushey/relay/internal/harness"
)

func (a *app) promptCtx() context.Context {
	return cmp.Or(a.modes.turnCtx(), context.Background())
}

type orchestratorHost struct{ a *app }

func (h orchestratorHost) promptCtx() context.Context {
	return cmp.Or(h.a.conversation.promptCtx(), h.a.promptCtx())
}

func (h orchestratorHost) Approve(p harness.Permission) bool {
	return h.a.prompter.approve(h.promptCtx(), "", "", projectRoot(context.Background()), false, p)
}

func (h orchestratorHost) Ask(questions []harness.Question) (map[string][]string, bool) {
	return h.a.prompter.questions(h.promptCtx(), "", "", questions)
}

func (h orchestratorHost) Notify(message string) { h.a.system(message) }

func (h orchestratorHost) Message(m harness.LiveMessage) {
	h.a.activity.message("", h.a.conversation.target(), m)
}

func (h orchestratorHost) Progress(tool string) { h.a.activity.progress("", tool) }

func (h orchestratorHost) Activity(ev harness.ActivityEvent) { h.a.activity.report("", ev) }

type jobHost struct {
	ctx                         context.Context
	a                           *app
	jobID, title, root, workDir string
	readOnly                    bool
	log                         *attemptLog
}

func (h jobHost) Approve(p harness.Permission) bool {
	if h.workDir != "" {
		p = resolvePaths(h.workDir, p)
	}
	return h.a.prompter.approve(h.ctx, h.jobID, h.title, h.root, h.readOnly, p)
}

func (h jobHost) Ask(questions []harness.Question) (map[string][]string, bool) {
	return h.a.prompter.questions(h.ctx, h.jobID, h.title, questions)
}

func (h jobHost) Notify(message string) { h.a.system(message) }

func (h jobHost) Message(m harness.LiveMessage) { h.a.activity.message(h.jobID, "", m) }

func (h jobHost) Progress(tool string) { h.a.activity.progress(h.jobID, tool) }

func (h jobHost) Activity(ev harness.ActivityEvent) {
	h.log.add(ev)
	h.a.activity.report(h.jobID, ev)
}

func resolvePaths(dir string, p harness.Permission) harness.Permission {
	p.Paths = slices.Clone(p.Paths)
	for i, path := range p.Paths {
		if path != "" && !filepath.IsAbs(path) {
			p.Paths[i] = filepath.Join(dir, path)
		}
	}
	return p
}

func projectRoot(ctx context.Context) string {
	if root, err := changes.Root(ctx); err == nil && root != "" {
		return root
	}
	cwd, _ := os.Getwd()
	return cwd
}
