package harness

import "testing"

func TestCleanSkillText(t *testing.T) {
	if got := CleanSkillText("  Deploy\n\tapp "); got != "Deploy app" {
		t.Fatalf("CleanSkillText = %q", got)
	}
}
