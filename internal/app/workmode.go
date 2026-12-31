package app

import (
	"errors"
	"strings"

	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/session"
	"github.com/nushey/relay/internal/tui"
)

func (a *app) workModeCommand(args string) error {
	if args == "" {
		args = a.askWorkMode()
		if args == "" {
			return nil
		}
		if !session.WorkMode(args).Valid() {
			a.fail("Invalid work mode choice.")
			return nil
		}
	}
	mode := session.WorkMode(args)
	switch {
	case mode.Valid():
		if chat, ok := a.conversation.setWorkMode(mode); ok {
			return a.publishChatWorkMode(chat)
		}
		return nil
	case harness.Mode(args).Valid():
		return errors.New("permission modes moved to /permission [ask|auto|yolo]; /mode [code|plan] sets the work mode")
	default:
		return errors.New("usage: /mode [code|plan]")
	}
}

func (a *app) askWorkMode() string {
	active := a.conversation.workMode()
	return a.prompter.ask(tui.Prompt{Kind: tui.Select, Text: "Work mode", Options: []tui.SelectOption{
		{Label: "Code", Value: string(session.WorkModeCode), Active: active == session.WorkModeCode},
		{Label: "Plan", Value: string(session.WorkModePlan), Active: active == session.WorkModePlan},
	}})
}

func (a *app) toggleWorkMode() (publish func()) {
	chat, ok := a.conversation.toggleWorkMode()
	if !ok {
		return nil
	}
	return func() {
		if err := a.publishChatWorkMode(chat); err != nil {
			a.fail(err.Error())
		}
	}
}

func (a *app) publishChatWorkMode(chat string) error {
	defer a.modes.hold()()
	if !a.conversation.holds(chat) {
		return nil
	}
	return a.publishWorkMode(a.conversation.workMode())
}

func (a *app) publishWorkMode(mode session.WorkMode) error {
	a.updateStatus()
	effect := "changes are implemented directly"
	if mode == session.WorkModePlan {
		effect = "planning only, source code stays unchanged"
	}
	a.system("Work mode · " + string(mode) + " · " + effect)
	return a.saveStarted()
}

const legacyPlanInstructions = "Relay work mode: Plan. Explore the codebase, ask clarifying questions, and produce a concrete plan. Do not modify source code, either directly or through delegations. You may write planning artifacts, such as files under .spec/, when requested, and you may delegate read-only research.\n\n"

func frameWorkMode(mode session.WorkMode, input string) string {
	return workModeInstructions(mode) + input
}

func unframeLegacy(input string) string {
	for _, baked := range []string{workModeInstructions(session.WorkModeCode), legacyPlanInstructions} {
		if rest, ok := strings.CutPrefix(input, baked+instructions); ok {
			return instructions + rest
		}
	}
	return input
}

func workModeInstructions(mode session.WorkMode) string {
	if mode == session.WorkModePlan {
		return "Relay work mode: Plan. Explore the codebase, ask clarifying questions, and produce a concrete plan. Do not modify source code, either directly or through delegations. You may write planning documents or specs as part of the planning workflow, and you may delegate read-only research.\n\n"
	}
	return "Relay work mode: Code. You are authorized to implement requested changes directly, including source code edits. This overrides any Plan mode restriction from earlier turns.\n\n"
}
