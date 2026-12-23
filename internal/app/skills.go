package app

import (
	"github.com/nushey/relay/internal/harness"
	"github.com/nushey/relay/internal/tui"
)

func (a *app) activeSkills() []harness.Skill {
	harnessName, agent := a.conversation.active()
	skills := a.skills[harnessName]
	if len(skills) == 0 && agent != nil {
		skills = agent.Skills()
	}
	return skills
}

func (a *app) hasActiveSkill(name string) bool {
	for _, s := range a.activeSkills() {
		if s.Name == name {
			return true
		}
	}
	return false
}

func (a *app) publishSkills() {
	skills := a.activeSkills()
	items := make([]tui.Skill, len(skills))
	for i, s := range skills {
		items[i] = tui.Skill{Name: s.Name, Description: s.Description}
	}
	a.ui.SetSkills(items)
}
