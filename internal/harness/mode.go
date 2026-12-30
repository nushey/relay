package harness

import "fmt"

type Mode string

const (
	ModeAsk  Mode = "ask"
	ModeAuto Mode = "auto"
	ModeYolo Mode = "yolo"
)

func (m Mode) Valid() bool { return m == ModeAsk || m == ModeAuto || m == ModeYolo }

func (m Mode) Rejected(harness, cli, reported string) error {
	if m == ModeAsk {
		return NewError(harness, KindModeRejected, fmt.Sprintf("%s did not apply the ask mode (reported %q)", cli, reported), nil)
	}
	return NewError(harness, KindModeRejected, fmt.Sprintf("%s did not apply the %s mode (reported %q). Use /permission ask", cli, m, reported), nil)
}
