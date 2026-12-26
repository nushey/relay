package harness

import "errors"

type ErrorKind string

const (
	KindQuota           ErrorKind = "quota"
	KindSessionNotFound ErrorKind = "session_not_found"
	KindAuth            ErrorKind = "auth"
	KindModeRejected    ErrorKind = "mode_rejected"
	KindEffortRejected  ErrorKind = "effort_rejected"
	KindProtocol        ErrorKind = "protocol"
)

var (
	ErrQuota                 = errors.New("quota exhausted")
	ErrSessionNotFound       = errors.New("native session not found")
	ErrAuth                  = errors.New("authentication required")
	ErrModeRejected          = errors.New("mode rejected")
	ErrLiveModeUnsupported   = errors.New("live mode switching unsupported")
	ErrEffortRejected        = errors.New("effort rejected")
	ErrLiveEffortUnsupported = errors.New("live effort switching unsupported")
)

type Error struct {
	Harness string
	Kind    ErrorKind
	Message string
	Cause   error
}

func (e *Error) Error() string { return e.Message }

func (e *Error) Unwrap() error { return e.Cause }

func (e *Error) Is(target error) bool {
	switch target {
	case ErrQuota:
		return e.Kind == KindQuota
	case ErrSessionNotFound:
		return e.Kind == KindSessionNotFound
	case ErrAuth:
		return e.Kind == KindAuth
	case ErrModeRejected:
		return e.Kind == KindModeRejected
	case ErrEffortRejected:
		return e.Kind == KindEffortRejected
	}
	return false
}

func NewError(harness string, kind ErrorKind, message string, cause error) error {
	return &Error{Harness: harness, Kind: kind, Message: message, Cause: cause}
}

func Quota(err error) bool {
	return errors.Is(err, ErrQuota)
}
