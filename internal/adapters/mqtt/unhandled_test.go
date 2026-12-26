package mqtt

import (
	"errors"
	"testing"

	"github.com/IQVO/equipment-emulator/internal/application/engine"
)

func TestOnlyFailuresNotRefusalsMarkTheConsumerSpan(t *testing.T) {
	broken := errors.New("publish failed")
	if got := unhandled(broken); !errors.Is(got, broken) {
		t.Errorf("unhandled(failure) = %v", got)
	}
	for _, refusal := range []error{nil, engine.ErrRobotDisconnected, engine.ErrUnknownRobot, ErrNotReady} {
		if got := unhandled(refusal); got != nil {
			t.Errorf("unhandled(%v) = %v, want nil", refusal, got)
		}
	}
}
