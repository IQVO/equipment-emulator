package engine

// The fault use case of the admin API and the change it makes to the world,
// kind by kind. (Moved verbatim out of engine.go when that file reached the
// 300-line budget; the validation and the record of a fault live in faults.go.)

import (
	"context"
	"errors"
	"fmt"
)

// InjectFault switches a fault on or off (the admin API's POST /faults). The
// fault is validated first (faults.go, previewLocked) so a refused fault leaves
// no record; an accepted one is recorded even when publishing its effect to
// the broker fails, because the world has changed.
func (e *Engine) InjectFault(ctx context.Context, f Fault) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, err := e.previewLocked(f); err != nil {
		return err
	}
	err := e.injectLocked(ctx, f)
	e.recordLocked(f, Source{Kind: SourceManual, Via: ViaAdminAPI})
	return err
}

// injectLocked changes the world for an already validated fault. The caller holds e.mu.
func (e *Engine) injectLocked(ctx context.Context, f Fault) error {
	now := e.clock.Now()
	switch f.Kind {
	case FaultRobotBlocked, FaultRobotBattery, FaultRobotDisconnect, FaultRobotFieldViolation:
		r, err := e.robot(f.Target)
		if err != nil {
			return err
		}
		switch f.Kind {
		case FaultRobotBlocked:
			r.SetBlocked(f.Active)
		case FaultRobotFieldViolation:
			r.SetFieldViolation(f.Active) // like ROBOT_BLOCKED: no forced publish, the next state carries it
		case FaultRobotBattery:
			r.SetStateOfCharge(f.Value)
		case FaultRobotDisconnect:
			man := r.Snapshot().Manufacturer
			if f.Active {
				e.disconnected[f.Target] = true
				return e.rp.PublishConnection(ctx, man, f.Target, connBroken, now)
			}
			delete(e.disconnected, f.Target)
			return errors.Join(e.rp.PublishConnection(ctx, man, f.Target, connOnline, now), e.publishState(ctx, f.Target, true, now))
		}
		return nil
	case FaultAsrsUnit, FaultAsrsNoRead:
		s, err := e.system(f.Target)
		if err != nil {
			return err
		}
		if f.Kind == FaultAsrsUnit {
			return s.SetUnitFault(f.Aisle, f.Active)
		}
		return s.SetNoRead(f.Port, f.Active)
	default:
		return fmt.Errorf("%w %q", ErrUnknownFaultKind, f.Kind)
	}
}
