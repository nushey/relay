package harness

import (
	"errors"
	"testing"
)

func TestModeValid(t *testing.T) {
	for mode, want := range map[Mode]bool{ModeAsk: true, ModeAuto: true, ModeYolo: true, "": false, "plan": false} {
		if mode.Valid() != want {
			t.Errorf("%q valid = %t", mode, !want)
		}
	}
}

func TestModeRejected(t *testing.T) {
	for mode, want := range map[Mode]string{
		ModeAsk:  `Codex did not apply the ask mode (reported "never")`,
		ModeAuto: `Codex did not apply the auto mode (reported "never"). Use /permission ask`,
	} {
		if err := mode.Rejected("codex", "Codex", "never"); !errors.Is(err, ErrModeRejected) || err.Error() != want {
			t.Errorf("%s rejection = %v", mode, err)
		}
	}
}
