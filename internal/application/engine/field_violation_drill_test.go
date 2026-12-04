package engine

// The ROBOT_FIELD_VIOLATION fault kind at the engine level (ADR 0009): the
// resume exactness, the combinations with a block, a disconnect and a new
// order, and when a drill on the kind counts as recovered.

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// mustInject injects or clears one robot fault of R1; the test fails on a refusal.
func mustInject(t *testing.T, e *Engine, kind FaultKind, active bool) {
	t.Helper()
	if err := e.InjectFault(context.Background(), Fault{Kind: kind, Target: "R1", Active: active}); err != nil {
		t.Fatal(err)
	}
}

// assertResumedLike fails unless got, a resumed robot, is in the same place on
// the same order as want, a robot that was never violated.
func assertResumedLike(t *testing.T, got, want robot.State) {
	t.Helper()
	if got.LastNodeID != want.LastNodeID || got.OrderID != want.OrderID || got.Driving != want.Driving ||
		math.Abs(got.Position.X-want.Position.X) > 1e-9 || len(got.NodeStates) != len(want.NodeStates) || len(got.EdgeStates) != len(want.EdgeStates) {
		t.Fatalf("resumed = %+v, want the never-violated robot %+v", got, want)
	}
}

// assertStandsViolated fails unless s is a robot that stands still at the
// origin with the violation reported and no error.
func assertStandsViolated(t *testing.T, s robot.State, what string) {
	t.Helper()
	if !s.FieldViolation || s.Driving || len(s.Errors) != 0 || s.Position.X != 0 {
		t.Fatalf("%s = %+v", what, s)
	}
}

// assertReconnectedDriving fails unless next, the first state a reconnected
// robot published, carries the cleared violation, no error and its order.
func assertReconnectedDriving(t *testing.T, next robot.State) {
	t.Helper()
	if next.FieldViolation || len(next.Errors) != 0 || next.OrderID != "o1" || next.Position.X < 2 || !next.Driving {
		t.Fatalf("the first state after the reconnect = %+v, want fieldViolation false, no error, the order kept, driving", next)
	}
}

// assertRecoveredDrivingAgain fails unless the drill's first track recovered
// the tick the robot drove again and the label transitions are exactly want.
func assertRecoveredDrivingAgain(t *testing.T, r RunResult, want []string) {
	t.Helper()
	f := r.Faults[0]
	if !f.Recovered || f.RecoveredAtSeconds != 20 || f.TimeToRecoverySeconds != 15 {
		t.Fatalf("the track must recover the tick the robot drives again: %+v", f)
	}
	var got []string
	for _, tr := range r.Transitions {
		got = append(got, tr.From+">"+tr.To)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("transitions = %v, want %v", got, want)
	}
}

// The same resume exactness as in the domain, read from the engine's read model
// and from the state it published.
func TestAFieldViolationResumesTheSameOrderFromTheSamePosition(t *testing.T) {
	ctx := context.Background()
	plain, prec := newEngine(t)
	_ = plain.HandleOrder(ctx, "R1", moveOrder())
	_ = plain.Step(ctx, 4*time.Second) // x = 4, mid-edge
	want := plain.Robots()[0]

	e, rec := newEngine(t)
	_ = e.HandleOrder(ctx, "R1", moveOrder())
	_ = e.Step(ctx, 2*time.Second) // x = 2
	mustInject(t, e, FaultRobotFieldViolation, true)
	_ = e.Step(ctx, 3*time.Second) // held at 2 for three seconds
	if s := e.Robots()[0]; s.Position.X != 2 || s.Driving || !s.FieldViolation || len(s.Errors) != 0 {
		t.Fatalf("violated: %+v", s)
	}
	mustInject(t, e, FaultRobotFieldViolation, false)
	_ = e.Step(ctx, 2*time.Second) // the same 4 s of driving in total
	assertResumedLike(t, e.Robots()[0], want)
	if last := rec.states[len(rec.states)-1]; last.FieldViolation || len(last.Errors) != 0 || !last.Driving || math.Abs(last.Position.X-4) > 1e-9 {
		t.Fatalf("the last published state = %+v", last)
	}
	if last := prec.states[len(prec.states)-1]; last.FieldViolation || len(last.Errors) != 0 {
		t.Fatalf("setup: the plain robot's last state = %+v", last)
	}
	assertPublishedFlagThenClear(t, rec.states)
}

// assertPublishedFlagThenClear fails unless the published states carry the
// violation at least once and its clear at least once.
func assertPublishedFlagThenClear(t *testing.T, states []robot.State) {
	t.Helper()
	var sawTrue, sawFalse bool
	for _, s := range states {
		sawTrue = sawTrue || s.FieldViolation
		sawFalse = sawFalse || !s.FieldViolation
	}
	if !sawTrue || !sawFalse {
		t.Fatalf("published states never carried fieldViolation true then false (%d states)", len(states))
	}
}

// Violated and blocked together; each cleared independently, in both orders.
// The block keeps its error; the violation keeps its flag; the robot
// drives only once both are gone, and finishes the SAME order.
func TestAFieldViolationAndABlockAreClearedIndependently(t *testing.T) {
	ctx := context.Background()
	inject := func(e *Engine, kind FaultKind, active bool) {
		t.Helper()
		if err := e.InjectFault(ctx, Fault{Kind: kind, Target: "R1", Active: active}); err != nil {
			t.Fatal(err)
		}
	}
	finish := func(e *Engine, what string) {
		t.Helper()
		_ = e.Step(ctx, 3*time.Second)
		if s := e.Robots()[0]; s.LastNodeID != "far" || s.Position.X != 5 || s.FieldViolation || len(s.Errors) != 0 || s.Driving {
			t.Fatalf("%s: after both clears = %+v, want the order finished at far", what, s)
		}
	}
	held := func(e *Engine, what string, violated bool, errs int) {
		t.Helper()
		_ = e.Step(ctx, time.Second)
		s := e.Robots()[0]
		if s.Position.X != 2 || s.Driving || s.FieldViolation != violated || len(s.Errors) != errs {
			t.Fatalf("%s: = %+v, want x 2, still, fieldViolation %v, %d error(s)", what, s, violated, errs)
		}
	}

	// order 1: the block goes first, the person stays
	a, _ := newEngine(t)
	_ = a.HandleOrder(ctx, "R1", moveOrder())
	_ = a.Step(ctx, 2*time.Second)
	inject(a, FaultRobotBlocked, true)
	inject(a, FaultRobotFieldViolation, true)
	held(a, "blocked and violated", true, 1)
	inject(a, FaultRobotBlocked, false)
	held(a, "violated only", true, 0)
	inject(a, FaultRobotFieldViolation, false)
	finish(a, "order 1")

	// order 2: the person leaves first, the obstacle stays
	b, _ := newEngine(t)
	_ = b.HandleOrder(ctx, "R1", moveOrder())
	_ = b.Step(ctx, 2*time.Second)
	inject(b, FaultRobotBlocked, true)
	inject(b, FaultRobotFieldViolation, true)
	held(b, "blocked and violated", true, 1)
	inject(b, FaultRobotFieldViolation, false)
	held(b, "blocked only", false, 1)
	inject(b, FaultRobotBlocked, false)
	finish(b, "order 2")
}

// An idle robot (no order) that is violated still reports
// fieldViolation true and driving false, with no error, in the read model and in
// the published state; the clear flips the flag.
func TestAnIdleRobotInAProtectiveFieldReportsTheViolationAndDrivesNothing(t *testing.T) {
	ctx := context.Background()
	e, rec := newEngine(t)
	before := len(rec.states)
	mustInject(t, e, FaultRobotFieldViolation, true)
	if len(rec.states) != before {
		t.Fatalf("the injection published %d states; it waits for the next step", len(rec.states)-before)
	}
	_ = e.Step(ctx, time.Second)
	s := e.Robots()[0]
	assertStandsViolated(t, s, "idle violated robot")
	if s.OrderID != "" {
		t.Fatalf("idle violated robot keeps an order: %+v", s)
	}
	assertStandsViolated(t, rec.states[len(rec.states)-1], "published")
	mustInject(t, e, FaultRobotFieldViolation, false)
	_ = e.Step(ctx, time.Second)
	if s := e.Robots()[0]; s.FieldViolation || len(s.Errors) != 0 || s.Driving || s.OrderID != "" {
		t.Fatalf("after the clear = %+v", s)
	}
}

// Violated, then disconnected; the violation is cleared while the robot
// is disconnected (the clear is accepted, nothing is published for a
// disconnected robot); on reconnect the very next state carries
// fieldViolation false and no error, and the robot resumes its order.
func TestAViolationClearedWhileDisconnectedReconnectsWithTheFlagFalse(t *testing.T) {
	ctx := context.Background()
	e, rec := newEngine(t)
	_ = e.HandleOrder(ctx, "R1", moveOrder())
	_ = e.Step(ctx, 2*time.Second)
	mustInject(t, e, FaultRobotFieldViolation, true)
	_ = e.Step(ctx, time.Second)
	if last := rec.states[len(rec.states)-1]; !last.FieldViolation {
		t.Fatalf("setup: the violated state was not published: %+v", last)
	}
	mustInject(t, e, FaultRobotDisconnect, true)
	if !e.IsDisconnected("R1") || rec.connections[len(rec.connections)-1] != "R1:CONNECTION_BROKEN" {
		t.Fatalf("disconnect: connected=%v, connections=%v", e.IsDisconnected("R1"), rec.connections)
	}
	n := len(rec.states)
	mustInject(t, e, FaultRobotFieldViolation, false) // the person leaves while the robot is off the broker
	if s := e.Robots()[0]; s.FieldViolation {
		t.Fatalf("the clear did not reach the robot: %+v", s)
	}
	_ = e.Step(ctx, time.Second)
	if len(rec.states) != n {
		t.Fatalf("a disconnected robot published %d states", len(rec.states)-n)
	}
	mustInject(t, e, FaultRobotDisconnect, false)
	if e.IsDisconnected("R1") || len(rec.states) != n+1 {
		t.Fatalf("reconnect: connected=%v, %d states published (want 1, forced)", !e.IsDisconnected("R1"), len(rec.states)-n)
	}
	// the simulation kept running while the robot was off the broker (as for
	// ROBOT_DISCONNECT): the state is past x 2, but it must carry the clear
	assertReconnectedDriving(t, rec.states[n])
	_ = e.Step(ctx, 3*time.Second)
	if s := e.Robots()[0]; s.LastNodeID != "far" || s.FieldViolation || len(s.Errors) != 0 {
		t.Fatalf("after the reconnect the robot did not finish its order: %+v", s)
	}
}

// A fresh order arriving while an idle robot is violated is accepted and
// kept, but not executed until the clear.
func TestAnOrderArrivingDuringAFieldViolationRunsAfterTheClear(t *testing.T) {
	ctx := context.Background()
	e, rec := newEngine(t)
	mustInject(t, e, FaultRobotFieldViolation, true)
	_ = e.Step(ctx, time.Second)
	if err := e.HandleOrder(ctx, "R1", moveOrder()); err != nil {
		t.Fatalf("the order must be accepted while violated: %v", err)
	}
	if last := rec.states[len(rec.states)-1]; last.OrderID != "o1" || !last.FieldViolation || last.Driving || len(last.Errors) != 0 {
		t.Fatalf("the state published for the accepted order = %+v, want the order, fieldViolation true, not driving, no error", last)
	}
	_ = e.Step(ctx, 3*time.Second)
	if s := e.Robots()[0]; s.Position.X != 0 || s.Driving || !s.FieldViolation || s.OrderID != "o1" {
		t.Fatalf("the order must not run while violated: %+v", s)
	}
	mustInject(t, e, FaultRobotFieldViolation, false)
	_ = e.Step(ctx, 5*time.Second)
	if s := e.Robots()[0]; s.LastNodeID != "far" || s.Position.X != 5 || s.FieldViolation || len(s.Errors) != 0 {
		t.Fatalf("after the clear the kept order did not run: %+v", s)
	}
}

// An order update for a robot violated mid-order is accepted and kept too: the
// update starts at the base end (far, the last released node) and extends the
// route, and runs after the clear.
func TestAnOrderUpdateDuringAFieldViolationRunsAfterTheClear(t *testing.T) {
	ctx := context.Background()
	u, _ := newEngine(t)
	_ = u.HandleOrder(ctx, "R1", moveOrder())
	_ = u.Step(ctx, 2*time.Second) // x = 2 on o1 (start -> far), base end "far"
	mustInject(t, u, FaultRobotFieldViolation, true)
	update := robot.Order{ID: "o1", UpdateID: 1, Nodes: []robot.Node{
		{ID: "far", Seq: 2, Released: true, Pos: robot.Position{X: 5}},
		{ID: "beyond", Seq: 4, Released: true, Pos: robot.Position{X: 8}},
	}, Edges: []robot.Edge{{ID: "e2", Seq: 3, Released: true, StartNodeID: "far", EndNodeID: "beyond"}}}
	if err := u.HandleOrder(ctx, "R1", update); err != nil {
		t.Fatalf("the update must be accepted while violated: %v", err)
	}
	_ = u.Step(ctx, 3*time.Second)
	if s := u.Robots()[0]; s.Position.X != 2 || s.Driving || !s.FieldViolation || s.OrderUpdateID != 1 {
		t.Fatalf("the update must not run while violated: %+v", s)
	}
	mustInject(t, u, FaultRobotFieldViolation, false)
	_ = u.Step(ctx, 6*time.Second) // 2 -> 8
	if s := u.Robots()[0]; s.LastNodeID != "beyond" || s.Position.X != 8 || s.FieldViolation || len(s.Errors) != 0 {
		t.Fatalf("after the clear the updated order did not run: %+v", s)
	}
}

// The state the engine hands to the publisher for a violated
// robot has the flag and NO error, and so does the read model; a repeated
// injection changes nothing (converges) and publishes nothing new.
func TestARepeatedFieldViolationInjectionPublishesNothingNew(t *testing.T) {
	ctx := context.Background()
	e, rec := newEngine(t)
	_ = e.HandleOrder(ctx, "R1", moveOrder())
	_ = e.Step(ctx, 2*time.Second)
	for i := range 2 {
		mustInject(t, e, FaultRobotFieldViolation, true)
		if i == 0 {
			_ = e.Step(ctx, time.Second)
		}
	}
	n := len(rec.states)
	_ = e.Step(ctx, time.Second) // nothing changed: no new state
	if len(rec.states) != n {
		t.Fatalf("a repeated injection made the robot publish %d new states", len(rec.states)-n)
	}
	if last := rec.states[len(rec.states)-1]; !last.FieldViolation || len(last.Errors) != 0 || last.Driving {
		t.Fatalf("published = %+v", last)
	}
	if got := e.ActiveFaults(); len(got) != 1 || got[0].Kind != FaultRobotFieldViolation {
		t.Fatalf("active faults = %+v, want exactly one ROBOT_FIELD_VIOLATION", got)
	}
}

// A robot that was driving when violated has recovered only when it is
// driving again or has nothing released left (ADR 0009). Here an obstacle
// arrives while the person stands in the field; when the violation is cleared
// the robot still stands (blocked, work released), so the track must NOT be
// recovered until the block goes too.
func TestAViolatedDrivingRobotRecoversOnlyWhenItDrivesAgain(t *testing.T) {
	ctx := context.Background()
	e, _ := scenarioEngine(t, ScenarioSpec{Name: "field-violation", Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(5), Kind: "inject_fault", FaultKind: "ROBOT_FIELD_VIOLATION", Target: "R1"},
		{AtSimSeconds: f64(15), Kind: "clear_fault", FaultKind: "ROBOT_FIELD_VIOLATION", Target: "R1"},
	}})
	if err := e.HandleOrder(ctx, "R1", longOrder("o1", 100)); err != nil {
		t.Fatal(err)
	}
	tick(t, e, 1, time.Second) // the robot is on its way when the run starts
	id := startRun(t, e, "field-violation")
	tick(t, e, 9, time.Second) // 9 s into the run: violated since 5 s (while driving)
	if f := result(t, e, id).Faults[0]; f.Fault.Kind != FaultRobotFieldViolation || !f.EffectObserved || f.EffectObservedAtSeconds != 5 {
		t.Fatalf("track at 9 s = %+v", f)
	}
	mustInject(t, e, FaultRobotBlocked, true) // an obstacle as well
	tick(t, e, 6, time.Second)                // 15 s: step 2 clears the violation; the robot is still blocked
	f := result(t, e, id).Faults[0]
	if !f.Cleared || f.ClearedAtSeconds != 15 || f.Recovered {
		t.Fatalf("at 15 s the track = %+v: cleared, but NOT recovered while the robot stands blocked with work released", f)
	}
	if r := result(t, e, id); r.Status != RunRunning {
		t.Fatalf("the run ended at 15 s although the robot never drove again: %+v", r)
	}
	tick(t, e, 4, time.Second) // 19 s: still blocked
	if f := result(t, e, id).Faults[0]; f.Recovered {
		t.Fatalf("recovered while still blocked: %+v", f)
	}
	mustInject(t, e, FaultRobotBlocked, false)
	tick(t, e, 2, time.Second) // 21 s: the robot drives again at 20 s
	r := result(t, e, id)
	if r.Status != RunDone || !r.Verdict.Pass {
		t.Fatalf("result = %+v", r)
	}
	assertRecoveredDrivingAgain(t, r, []string{"DRIVING>SAFETY:FIELD_VIOLATION", "SAFETY:FIELD_VIOLATION>ERROR:ROBOT_BLOCKED", "ERROR:ROBOT_BLOCKED>DRIVING"})
}

// A robot kind the dry run does not handle is refused there and then, never
// previewed as an empty change.
func TestADryRunRefusesARobotKindItDoesNotHandle(t *testing.T) {
	e, _ := newEngine(t)
	err := e.previewRobotLocked(&FaultChange{}, Fault{Kind: "ROBOT_MADE_UP", Target: "R1", Active: true}, false)
	if !errors.Is(err, ErrUnknownFaultKind) {
		t.Fatalf("an unhandled robot kind in a dry run = %v, want ErrUnknownFaultKind", err)
	}
}
