package app

import (
	"slices"
	"strings"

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
	return slices.ContainsFunc(a.activeSkills(), func(s harness.Skill) bool { return s.Name == name })
}

func (a *app) publishSkills() {
	skills := a.activeSkills()
	items := make([]tui.Skill, len(skills))
	for i, s := range skills {
		items[i] = tui.Skill{Name: s.Name, Description: s.Description}
	}
	a.ui.SetSkills(items)
}

func (a *app) skillCommand(filter string) {
	skills := a.activeSkills()
	if len(skills) == 0 {
		if name, _ := a.conversation.active(); name != "" {
			a.system("No skills available for " + name + ".")
		} else {
			a.system("No skills available.")
		}
		return
	}
	a.publishSkills()
	needle := strings.ToLower(filter)
	var lines []string
	for _, s := range skills {
		if !strings.Contains(strings.ToLower(s.Name), needle) && !strings.Contains(strings.ToLower(s.Description), needle) {
			continue
		}
		line := "/" + s.Name
		if s.Description != "" {
			line += " · " + s.Description
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		a.system("No matching skills.")
		return
	}
	a.system(strings.Join(lines, "\n"))
}
