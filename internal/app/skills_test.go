package app

import (
	"context"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/harness/harnesstest"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func TestSkillCommandListingFilteringAndPassthrough(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.skills = map[string][]harness.Skill{
		"fake": {
			{Name: "review", Description: "Inspect diffs"},
			{Name: "bare", Description: ""},
		},
	}
	var output strings.Builder
	var published [][]tui.Skill
	a.setUI(tui.UI{
		Emit:   captureUI(&output).Emit,
		Skills: func(list []tui.Skill) { published = append(published, list) },
	})
	a.principal = func(_ context.Context, name, model, resume string) (harness.Agent, error) {
		if name == "alt" {
			return &harnesstest.Agent{NativeID: "alt-1", ModelName: model, OnSkills: func() []harness.Skill {
				return []harness.Skill{{Name: "plan", Description: "Outline steps"}}
			}}, nil
		}
		return &harnesstest.Agent{NativeID: "fake-1", ModelName: model}, nil
	}

	if handled, err := a.command(t.Context(), "/skill"); !handled || err != nil {
		t.Fatalf("/skill = %v, %v", handled, err)
	}
	if !strings.Contains(output.String(), "/review · Inspect diffs") || !strings.Contains(output.String(), "/bare") {
		t.Fatalf("unexpected /skill output:\n%s", output.String())
	}

	output.Reset()
	if handled, err := a.command(t.Context(), "/skill diffs"); !handled || err != nil {
		t.Fatalf("/skill diffs = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "/review · Inspect diffs" {
		t.Fatalf("filtered /skill output = %q", output.String())
	}

	output.Reset()
	if handled, err := a.command(t.Context(), "/skill nope"); !handled || err != nil {
		t.Fatalf("/skill nope = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "No matching skills." {
		t.Fatalf("unmatched /skill output = %q", output.String())
	}

	if handled, err := a.command(t.Context(), "/review main.go"); handled || err != nil {
		t.Fatalf("active skill should pass through to chat, got handled=%v err=%v", handled, err)
	}
	if handled, err := a.command(t.Context(), "/plan task"); !handled || err == nil || !strings.Contains(err.Error(), "unknown command /plan") {
		t.Fatalf("inactive skill should be rejected, got handled=%v err=%v", handled, err)
	}
	if handled, err := a.command(t.Context(), "/typo"); !handled || err == nil || !strings.Contains(err.Error(), "unknown command /typo") {
		t.Fatalf("unknown command should be rejected, got handled=%v err=%v", handled, err)
	}

	if err := a.open(t.Context(), "alt", "x", ""); err != nil {
		t.Fatal(err)
	}
	if len(published) == 0 || !reflect.DeepEqual(published[len(published)-1], []tui.Skill{{Name: "plan", Description: "Outline steps"}}) {
		t.Fatalf("skills not refreshed via live agent fallback on open: %+v", published)
	}
	if handled, err := a.command(t.Context(), "/plan task"); handled || err != nil {
		t.Fatalf("switched active skill should pass through to chat, got handled=%v err=%v", handled, err)
	}

	a.skills = map[string][]harness.Skill{}
	a.conversation.agent = &harnesstest.Agent{NativeID: "empty-1", ModelName: "m"}
	a.conversation.history.Harness = "empty"
	output.Reset()
	if handled, err := a.command(t.Context(), "/skill"); !handled || err != nil {
		t.Fatalf("empty /skill = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "No skills available for empty." {
		t.Fatalf("empty harness /skill output = %q", output.String())
	}

	a.conversation.history.Harness = ""
	output.Reset()
	if handled, err := a.command(t.Context(), "/skill"); !handled || err != nil {
		t.Fatalf("no-harness /skill = %v, %v", handled, err)
	}
	if strings.TrimSpace(output.String()) != "No skills available." {
		t.Fatalf("no harness /skill output = %q", output.String())
	}

	a.publishSkills()
	if len(published[len(published)-1]) != 0 {
		t.Fatalf("switching to skill-less harness should publish empty slice, got %+v", published[len(published)-1])
	}
}

func TestSkillCommandPublishesLateLiveSkills(t *testing.T) {
	store := tempStore(t, false)
	a := fakeApp(t, store, session.History{}, nil, nil)
	a.skills = map[string][]harness.Skill{}
	var published [][]tui.Skill
	a.setUI(tui.UI{
		Emit:   func(tui.Entry) {},
		Skills: func(list []tui.Skill) { published = append(published, list) },
	})
	var live atomic.Value
	live.Store([]harness.Skill(nil))
	agent := &harnesstest.Agent{
		NativeID: "agy-1", ModelName: "m",
		OnSkills: func() []harness.Skill { return live.Load().([]harness.Skill) },
		OnTurn: func(context.Context, string) (string, error) {
			live.Store([]harness.Skill{{Name: "deploy", Description: "Deploy app"}})
			return "ok", nil
		},
	}
	a.principal = func(context.Context, string, string, string) (harness.Agent, error) {
		return agent, nil
	}
	if err := a.open(t.Context(), "fake", "m", ""); err != nil {
		t.Fatal(err)
	}
	if len(published[len(published)-1]) != 0 {
		t.Fatalf("expected empty skills on initial open, got %+v", published)
	}

	live.Store([]harness.Skill{{Name: "review", Description: "Review diff"}})
	if handled, err := a.command(t.Context(), "/skill"); !handled || err != nil {
		t.Fatalf("/skill = %v, %v", handled, err)
	}
	wantReview := []tui.Skill{{Name: "review", Description: "Review diff"}}
	if !reflect.DeepEqual(published[len(published)-1], wantReview) {
		t.Fatalf("expected /skill to publish late skills, got %+v", published)
	}

	if err := a.chat(t.Context(), "trigger turn"); err != nil {
		t.Fatal(err)
	}
	wantDeploy := []tui.Skill{{Name: "deploy", Description: "Deploy app"}}
	if !reflect.DeepEqual(published[len(published)-1], wantDeploy) {
		t.Fatalf("expected chat() to publish late skills after turn, got %+v", published)
	}
}
