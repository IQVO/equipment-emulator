package engine

import (
	"context"
	"reflect"
	"testing"
	"time"

	"pgregory.net/rapid"
)

// propFailer is what *testing.T and *rapid.T have in common.
type propFailer interface {
	Helper()
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}

// propEngine is a fresh engine over the test world.
func propEngine(tb propFailer) *Engine {
	tb.Helper()
	clock, robots, systems, nodes, err := world().Build(time.Date(2026, 11, 19, 8, 0, 0, 0, time.UTC))
	if err != nil {
		tb.Fatal(err)
	}
	rec := &recorder{}
	return New(clock, robots, systems, nodes, rec, rec)
}

func genFault() *rapid.Generator[Fault] {
	return rapid.Custom(func(t *rapid.T) Fault {
		return Fault{
			Kind: rapid.SampledFrom([]FaultKind{FaultRobotBlocked, FaultRobotBattery, FaultRobotDisconnect, FaultRobotFieldViolation,
				FaultAsrsUnit, FaultAsrsNoRead, "BOGUS"}).Draw(t, "kind"),
			Target: rapid.SampledFrom([]string{"R1", "ASRS1", "NOPE", ""}).Draw(t, "target"),
			Aisle:  rapid.IntRange(-1, 3).Draw(t, "aisle"),
			Port:   rapid.SampledFrom([]string{"IN1", "OUT1", "NOPE", ""}).Draw(t, "port"),
			Active: rapid.Bool().Draw(t, "active"),
			Value:  rapid.Float64Range(-10, 110).Draw(t, "value"),
		}
	})
}

// checkApplyFault holds for any fault on any engine state.
func checkApplyFault(t propFailer, e *Engine, f Fault) {
	t.Helper()
	ctx := context.Background()
	before := e.ActiveFaults()
	robotsBefore := e.Robots()
	dry, dryErr := e.ApplyFault(ctx, f, true)
	if !reflect.DeepEqual(before, e.ActiveFaults()) || !reflect.DeepEqual(robotsBefore, e.Robots()) {
		t.Fatalf("a dry run of %+v changed the world", f)
	}
	got, err := e.ApplyFault(ctx, f, false)
	if (dryErr == nil) != (err == nil) {
		t.Fatalf("%+v: the dry run says %v, the real call %v", f, dryErr, err)
	}
	if err != nil {
		if !reflect.DeepEqual(before, e.ActiveFaults()) {
			t.Fatalf("a refused fault %+v (%v) changed the active faults", f, err)
		}
		return
	}
	if dry.Applied || !got.Applied {
		t.Fatalf("Applied: dry=%v real=%v", dry.Applied, got.Applied)
	}
	got.Applied = false
	if !reflect.DeepEqual(dry, got) {
		t.Fatalf("a dry run and the real call differ for %+v:\n dry  %+v\n real %+v", f, dry, got)
	}
	again, err := e.ApplyFault(ctx, f, false)
	if err != nil {
		t.Fatalf("repeating %+v: %v", f, err)
	}
	if again.Changed {
		t.Fatalf("repeating %+v reports a change: %+v", f, again)
	}
}

// TestApplyFaultProp: ApplyFault validates the same way dry or not; a dry run changes nothing and
// reports what the real call then does (same value but Applied); a refusal changes nothing;
// repeating an applied fault reports no change.
func TestApplyFaultProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		e := propEngine(t)
		for _, f := range rapid.SliceOfN(genFault(), 1, 8).Draw(t, "faults") {
			checkApplyFault(t, e, f)
			if err := e.Step(context.Background(), time.Duration(rapid.IntRange(0, 3000).Draw(t, "stepMs"))*time.Millisecond); err != nil {
				t.Fatalf("Step: %v", err)
			}
		}
	})
}

// FuzzApplyFault is the same contract for arbitrary fault fields.
func FuzzApplyFault(f *testing.F) {
	f.Add("ROBOT_BLOCKED", "R1", 0, "", true, 0.0)
	f.Add("ASRS_UNIT", "ASRS1", 1, "", true, 0.0)
	f.Add("ASRS_NO_READ", "ASRS1", 0, "OUT1", false, 0.0)
	f.Add("ROBOT_BATTERY", "R1", 0, "", true, 12.5)
	f.Add("ROBOT_BATTERY", "R1", 0, "", true, -1e308)
	f.Add("", "", -1, "", false, 0.0)
	f.Fuzz(func(t *testing.T, kind, target string, aisle int, port string, active bool, value float64) {
		checkApplyFault(t, propEngine(t), Fault{Kind: FaultKind(kind), Target: target, Aisle: aisle, Port: port, Active: active, Value: value})
	})
}
