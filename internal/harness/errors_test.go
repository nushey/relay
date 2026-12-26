package harness

import (
	"errors"
	"fmt"
	"testing"
)

func TestErrorKinds(t *testing.T) {
	sentinels := []error{ErrQuota, ErrSessionNotFound, ErrAuth, ErrModeRejected, ErrEffortRejected, ErrLiveEffortUnsupported}
	for kind, want := range map[ErrorKind]error{
		KindQuota: ErrQuota, KindSessionNotFound: ErrSessionNotFound, KindAuth: ErrAuth, KindModeRejected: ErrModeRejected, KindEffortRejected: ErrEffortRejected, KindProtocol: nil,
	} {
		cause := errors.New("cause")
		err := fmt.Errorf("open: %w", NewError("codex", kind, "failed", cause))
		var typed *Error
		if !errors.As(err, &typed) || typed.Harness != "codex" || typed.Kind != kind || typed.Error() != "failed" || !errors.Is(err, cause) {
			t.Errorf("%s error = %#v", kind, typed)
		}
		for _, sentinel := range sentinels {
			if errors.Is(err, sentinel) != (sentinel == want) {
				t.Errorf("%s matches %v = %t", kind, sentinel, sentinel != want)
			}
		}
		if Quota(err) != (kind == KindQuota) {
			t.Errorf("Quota(%s) = %t", kind, Quota(err))
		}
	}
}
