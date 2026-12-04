package engine

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

func configured(t *testing.T) (*Engine, *recorder) {
	t.Helper()
	e, rec := newEngine(t)
	e.Configure(world(), 4)
	return e, rec
}

func TestClockReportsSimulatedTimeAndSpeed(t *testing.T) {
	e, _ := configured(t)
	start := e.Now()
	_ = e.Step(context.Background(), 30*time.Second)
	c := e.Clock()
	if c.Speed != 4 || !c.Now.Equal(start.Add(30*time.Second)) {
		t.Fatalf("clock = %+v, want speed 4 at %s", c, start.Add(30*time.Second))
	}
}

func TestInjectFaultIsRecordedAndClearedFromTheActiveList(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	if got := e.ActiveFaults(); len(got) != 0 {
		t.Fatalf("a fresh world has faults: %+v", got)
	}
	for _, f := range []Fault{
		{Kind: FaultRobotBlocked, Target: "R1", Active: true},
		{Kind: FaultAsrsUnit, Target: "ASRS1", Aisle: 1, Active: true},
		{Kind: FaultAsrsNoRead, Target: "ASRS1", Port: "OUT1", Active: true},
		{Kind: FaultRobotBattery, Target: "R1", Value: 7, Active: true},
		{Kind: FaultRobotDisconnect, Target: "R1", Active: true},
		{Kind: FaultRobotFieldViolation, Target: "R1", Active: true},
	} {
		if err := e.InjectFault(ctx, f); err != nil {
			t.Fatalf("inject %+v: %v", f, err)
		}
	}
	got := e.ActiveFaults()
	if len(got) != 6 {
		t.Fatalf("active faults = %+v, want 6", got)
	}
	// sorted by kind, then target, aisle, port: stable output for an agent
	want := []FaultKind{FaultAsrsNoRead, FaultAsrsUnit, FaultRobotBattery, FaultRobotBlocked, FaultRobotDisconnect, FaultRobotFieldViolation}
	for i, k := range want {
		if got[i].Kind != k || !got[i].Active {
			t.Fatalf("active[%d] = %+v, want kind %s", i, got[i], k)
		}
	}
	if got[2].Value != 7 {
		t.Fatalf("battery value = %v, want 7", got[2].Value)
	}
	// the REST path (active=false) clears the record
	if err := e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1"}); err != nil {
		t.Fatal(err)
	}
	if n := len(e.ActiveFaults()); n != 5 {
		t.Fatalf("active faults after clear = %d, want 5", n)
	}
	if got[5].Kind != FaultRobotFieldViolation || got[5].Aisle != 0 || got[5].Port != "" || got[5].Value != 0 {
		t.Fatalf("the field violation takes no parameter: %+v", got[5])
	}
}

func TestInjectFaultKeepsOneRecordPerFault(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	for range 3 {
		_ = e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true, Aisle: 9, Port: "junk", Value: 3})
	}
	got := e.ActiveFaults()
	if len(got) != 1 || got[0].Aisle != 0 || got[0].Port != "" || got[0].Value != 0 {
		t.Fatalf("active = %+v, want one normalised ROBOT_BLOCKED record", got)
	}
}

func TestApplyFaultDryRunChangesNothing(t *testing.T) {
	e, rec := configured(t)
	ctx := context.Background()
	before := e.Robots()[0]
	ch, err := e.ApplyFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Applied || !ch.Changed || ch.Op != "inject" || ch.Before != "not blocked" || ch.After != "blocked" || len(ch.Effects) == 0 {
		t.Fatalf("dry run = %+v", ch)
	}
	if len(e.ActiveFaults()) != 0 || len(e.Robots()[0].Errors) != len(before.Errors) {
		t.Fatalf("a dry run changed the world: faults %+v, robot %+v", e.ActiveFaults(), e.Robots()[0])
	}
	if len(rec.connections) != 0 || len(rec.states) != 0 {
		t.Fatalf("a dry run published: %+v", rec)
	}
}

type appliedCase struct {
	name          string
	inject        Fault
	before, after string
	check         func(t *testing.T, e *Engine)
}

func appliedCases() []appliedCase {
	return []appliedCase{
		{"blocked", Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true}, "not blocked", "blocked", func(t *testing.T, e *Engine) {
			if es := e.Robots()[0].Errors; len(es) != 1 || es[0].Type != robot.ErrRobotBlocked {
				t.Fatalf("robot errors = %+v", es)
			}
		}},
		{"field violation", Fault{Kind: FaultRobotFieldViolation, Target: "R1", Active: true}, "no field violation", "field violation", func(t *testing.T, e *Engine) {
			if s := e.Robots()[0]; !s.FieldViolation || len(s.Errors) != 0 {
				t.Fatalf("robot = %+v, want the flag and no error", s)
			}
		}},
		{"disconnect", Fault{Kind: FaultRobotDisconnect, Target: "R1", Active: true}, "connected", "disconnected", func(t *testing.T, e *Engine) {
			if !e.IsDisconnected("R1") {
				t.Fatal("robot still connected")
			}
		}},
		{"asrs unit", Fault{Kind: FaultAsrsUnit, Target: "ASRS1", Aisle: 1, Active: true}, "unit not held", "unit held", func(t *testing.T, e *Engine) {
			_ = e.Step(context.Background(), time.Second)
			if v, _ := e.Asrs("ASRS1"); v.Units[0].State != asrs.UnitHeld {
				t.Fatalf("unit = %+v", v.Units[0])
			}
		}},
		{"no read", Fault{Kind: FaultAsrsNoRead, Target: "ASRS1", Port: "OUT1", Active: true}, "reads containers", "no-read", func(t *testing.T, e *Engine) {
			if len(e.ActiveFaults()) != 1 {
				t.Fatal("not recorded")
			}
		}},
		{"battery", Fault{Kind: FaultRobotBattery, Target: "R1", Value: 12.5, Active: true}, "stateOfCharge 100", "stateOfCharge 12.5", func(t *testing.T, e *Engine) {
			if soc := e.Robots()[0].StateOfCharge; soc != 12.5 {
				t.Fatalf("soc = %v", soc)
			}
		}},
	}
}

func TestApplyFaultAppliesWhatTheDryRunAnnounced(t *testing.T) {
	for _, tc := range appliedCases() {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := configured(t)
			ctx := context.Background()
			dry, err := e.ApplyFault(ctx, tc.inject, true)
			if err != nil {
				t.Fatal(err)
			}
			done, err := e.ApplyFault(ctx, tc.inject, false)
			if err != nil {
				t.Fatal(err)
			}
			if !done.Applied || dry.Applied {
				t.Fatalf("applied flags: dry %v done %v", dry.Applied, done.Applied)
			}
			// exactly what the dry run said is what happened
			dry.Applied = true
			if dry.Before != tc.before || dry.After != tc.after || !sameChange(dry, done) {
				t.Fatalf("dry run %+v differs from the applied change %+v (want %q -> %q)", dry, done, tc.before, tc.after)
			}
			tc.check(t, e)
		})
	}
}

func sameChange(a, b FaultChange) bool {
	if a.Fault != b.Fault || a.Op != b.Op || a.Applied != b.Applied || a.Changed != b.Changed || a.Before != b.Before || a.After != b.After || len(a.Effects) != len(b.Effects) {
		return false
	}
	for i := range a.Effects {
		if a.Effects[i] != b.Effects[i] {
			return false
		}
	}
	return true
}

func TestApplyFaultRepeatedIsAnUnchangedNoOp(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	f := Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true}
	if _, err := e.ApplyFault(ctx, f, false); err != nil {
		t.Fatal(err)
	}
	ch, err := e.ApplyFault(ctx, f, true)
	if err != nil || ch.Changed || ch.Before != "blocked" || ch.After != "blocked" {
		t.Fatalf("repeat = %+v, %v", ch, err)
	}
	f.Active = false
	ch, err = e.ApplyFault(ctx, f, true)
	if err != nil || !ch.Changed || ch.Op != "clear" || ch.Before != "blocked" || ch.After != "not blocked" {
		t.Fatalf("clear preview = %+v, %v", ch, err)
	}
	if _, err := e.ApplyFault(ctx, f, false); err != nil {
		t.Fatal(err)
	}
	ch, _ = e.ApplyFault(ctx, f, true)
	if ch.Changed {
		t.Fatalf("clearing a clear fault must be unchanged: %+v", ch)
	}
	if len(e.Robots()[0].Errors) != 0 {
		t.Fatalf("robot errors after clear = %+v", e.Robots()[0].Errors)
	}
}

// The dry run names what the broker will see: the safety state, and no error.
func TestApplyFaultFieldViolationPreviewNamesTheSafetyStateAndNoError(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	ch, err := e.ApplyFault(ctx, Fault{Kind: FaultRobotFieldViolation, Target: "R1", Active: true}, true)
	if err != nil || len(ch.Effects) != 1 || !strings.Contains(ch.Effects[0], "robot R1 stops") ||
		!strings.Contains(ch.Effects[0], "safetyState.fieldViolation true") || !strings.Contains(ch.Effects[0], "no errors[] entry") {
		t.Fatalf("inject preview = %+v, %v", ch, err)
	}
	if _, err := e.ApplyFault(ctx, Fault{Kind: FaultRobotFieldViolation, Target: "R1", Active: true}, false); err != nil {
		t.Fatal(err)
	}
	ch, err = e.ApplyFault(ctx, Fault{Kind: FaultRobotFieldViolation, Target: "R1"}, true)
	if err != nil || len(ch.Effects) != 1 || !strings.Contains(ch.Effects[0], "robot R1 resumes its order") ||
		!strings.Contains(ch.Effects[0], "safetyState.fieldViolation false") {
		t.Fatalf("clear preview = %+v, %v", ch, err)
	}
}

func TestApplyFaultClearBatteryDropsTheRecordAndKeepsTheCharge(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	if _, err := e.ApplyFault(ctx, Fault{Kind: FaultRobotBattery, Target: "R1", Value: 5, Active: true}, false); err != nil {
		t.Fatal(err)
	}
	ch, err := e.ApplyFault(ctx, Fault{Kind: FaultRobotBattery, Target: "R1"}, false)
	if err != nil || !ch.Applied || !ch.Changed || ch.Op != "clear" {
		t.Fatalf("clear = %+v, %v", ch, err)
	}
	if len(e.ActiveFaults()) != 0 || e.Robots()[0].StateOfCharge != 5 {
		t.Fatalf("faults %+v, soc %v: the record goes, the charge stays", e.ActiveFaults(), e.Robots()[0].StateOfCharge)
	}
}

func TestApplyFaultDisconnectPublishesLikeInjectFault(t *testing.T) {
	e, rec := configured(t)
	ctx := context.Background()
	if _, err := e.ApplyFault(ctx, Fault{Kind: FaultRobotDisconnect, Target: "R1", Active: true}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ApplyFault(ctx, Fault{Kind: FaultRobotDisconnect, Target: "R1"}, false); err != nil {
		t.Fatal(err)
	}
	if len(rec.connections) != 2 || rec.connections[0] != "R1:CONNECTION_BROKEN" || rec.connections[1] != "R1:ONLINE" {
		t.Fatalf("connections = %v", rec.connections)
	}
}

func TestApplyFaultRejectsWhatInjectFaultRejects(t *testing.T) {
	e, _ := configured(t)
	ctx := context.Background()
	cases := []struct {
		name string
		f    Fault
		want error
	}{
		{"unknown robot", Fault{Kind: FaultRobotBlocked, Target: "R9", Active: true}, ErrUnknownRobot},
		{"field violation unknown robot", Fault{Kind: FaultRobotFieldViolation, Target: "R9", Active: true}, ErrUnknownRobot},
		{"unknown asrs", Fault{Kind: FaultAsrsUnit, Target: "NOPE", Aisle: 1, Active: true}, ErrUnknownAsrs},
		{"unknown kind", Fault{Kind: "ROBOT_EXPLODES", Target: "R1", Active: true}, ErrUnknownFaultKind},
		{"empty kind", Fault{Target: "R1", Active: true}, ErrUnknownFaultKind},
	}
	for _, tc := range cases {
		for _, dry := range []bool{true, false} {
			if _, err := e.ApplyFault(ctx, tc.f, dry); !errors.Is(err, tc.want) {
				t.Errorf("%s (dry=%v): err = %v, want %v", tc.name, dry, err, tc.want)
			}
		}
	}
	var rej *asrs.RejectError
	if _, err := e.ApplyFault(ctx, Fault{Kind: FaultAsrsUnit, Target: "ASRS1", Aisle: 7, Active: true}, true); !errors.As(err, &rej) || rej.Reason != asrs.ReasonInvalidPosition {
		t.Errorf("bad aisle: %v", err)
	}
	if _, err := e.ApplyFault(ctx, Fault{Kind: FaultAsrsNoRead, Target: "ASRS1", Port: "IN1", Active: true}, true); !errors.As(err, &rej) || rej.Reason != asrs.ReasonWrongPortKind {
		t.Errorf("input port no-read: %v", err)
	}
	if _, err := e.ApplyFault(ctx, Fault{Kind: FaultAsrsNoRead, Target: "ASRS1", Port: "ZZ", Active: true}, true); !errors.As(err, &rej) || rej.Reason != asrs.ReasonUnknownPort {
		t.Errorf("unknown port: %v", err)
	}
	if len(e.ActiveFaults()) != 0 {
		t.Fatalf("a rejected fault was recorded: %+v", e.ActiveFaults())
	}
}

func TestResetWorldWithoutAWorldIsRefused(t *testing.T) {
	e, _ := newEngine(t)
	if _, err := e.ResetWorld(context.Background(), false); !errors.Is(err, ErrNoWorld) {
		t.Fatalf("err = %v, want ErrNoWorld", err)
	}
}

func dirty(t *testing.T, e *Engine) {
	t.Helper()
	ctx := context.Background()
	if err := e.InjectFault(ctx, Fault{Kind: FaultRobotDisconnect, Target: "R1", Active: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.InjectFault(ctx, Fault{Kind: FaultAsrsUnit, Target: "ASRS1", Aisle: 1, Active: true}); err != nil {
		t.Fatal(err)
	}
	if err := e.Seed("ASRS1", asrs.Position{Aisle: 1, Level: 1, Slot: 1, Depth: 1}, "C1"); err != nil {
		t.Fatal(err)
	}
	if err := e.PlaceAtPort("ASRS1", "IN1", "C2"); err != nil {
		t.Fatal(err)
	}
}

func TestResetWorldDryRunReportsAndChangesNothing(t *testing.T) {
	e, rec := configured(t)
	dirty(t, e)
	published := len(rec.connections)
	plan, err := e.ResetWorld(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Applied || plan.Robots != 1 || plan.Asrs != 1 || plan.ContainersDiscarded != 2 || len(plan.FaultsCleared) != 2 {
		t.Fatalf("plan = %+v", plan)
	}
	if len(e.ActiveFaults()) != 2 || !e.IsDisconnected("R1") || len(rec.connections) != published {
		t.Fatal("a dry run reset the world")
	}
	if v, _ := e.Asrs("ASRS1"); len(v.Slots) != 1 {
		t.Fatalf("a dry run emptied the rack: %+v", v)
	}
}

func TestResetWorldRestoresTheWorldFileAndReannouncesTheRobots(t *testing.T) {
	e, rec := configured(t)
	dirty(t, e)
	clockBefore := e.Now()
	plan, err := e.ResetWorld(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Applied || plan.ContainersDiscarded != 2 || len(plan.FaultsCleared) != 2 {
		t.Fatalf("plan = %+v", plan)
	}
	if len(e.ActiveFaults()) != 0 || e.IsDisconnected("R1") {
		t.Fatal("faults survived the reset")
	}
	v, _ := e.Asrs("ASRS1")
	if len(v.Slots) != 0 || v.Ports["IN1"] != "" {
		t.Fatalf("rack survived the reset: %+v", v)
	}
	if e.Now().Before(clockBefore) {
		t.Fatal("simulated time went backwards")
	}
	// the broker sees ONLINE again, then the factsheet and the state
	last := rec.connections[len(rec.connections)-1]
	if last != "R1:ONLINE" || rec.factsheets == 0 {
		t.Fatalf("connections %v factsheets %d: the robot was not re-announced", rec.connections, rec.factsheets)
	}
	// the unit is no longer held after a tick
	_ = e.Step(context.Background(), time.Second)
	if v, _ := e.Asrs("ASRS1"); v.Units[0].State == asrs.UnitHeld {
		t.Fatal("unit still held")
	}
}
