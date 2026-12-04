package engine

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// Named scenarios and their results (EE-F1, ADR 0008). A run is driven by the
// simulated clock only; what it reports is what the engine itself observed.

func scenarioEngine(t *testing.T, sc ...ScenarioSpec) (*Engine, *recorder) {
	t.Helper()
	w := worldWith(sc...)
	w.Robots[0].ChargePerSecond = 1
	clock, robots, systems, nodes, err := w.Build(testStart)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	e := New(clock, robots, systems, nodes, rec, rec)
	e.Configure(w, 1)
	return e, rec
}

// tick steps the simulation n times by dt.
func tick(t *testing.T, e *Engine, n int, dt time.Duration) {
	t.Helper()
	for range n {
		if err := e.Step(context.Background(), dt); err != nil {
			t.Fatal(err)
		}
	}
}

func startRun(t *testing.T, e *Engine, name string) string {
	t.Helper()
	plan, err := e.RunScenario(name, false)
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Applied || plan.RunID == "" {
		t.Fatalf("plan = %+v", plan)
	}
	return plan.RunID
}

func result(t *testing.T, e *Engine, id string) RunResult {
	t.Helper()
	r, err := e.ScenarioResult(id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// eq reports a difference between what a result says and what the test expects.
func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func longOrder(id string, to float64) robot.Order {
	return robot.Order{ID: id, Nodes: []robot.Node{
		{ID: "a", Released: true, Pos: robot.Position{X: 0, MapID: "S1"}},
		{ID: "b", Seq: 2, Released: true, Pos: robot.Position{X: to, MapID: "S1"}},
	}, Edges: []robot.Edge{{ID: "e", Seq: 1, Released: true, StartNodeID: "a", EndNodeID: "b"}}}
}

func TestListScenariosFromTheWorld(t *testing.T) {
	e, _ := scenarioEngine(t, blockAndClear())
	got, err := e.Scenarios()
	if err != nil || len(got) != 1 || got[0].Name != "block-and-clear" {
		t.Fatalf("scenarios = %+v, %v", got, err)
	}
	bare := New(nil, nil, nil, nil, nil, nil)
	if _, err := bare.Scenarios(); !errors.Is(err, ErrNoWorld) {
		t.Fatalf("an engine without a world file: err = %v, want ErrNoWorld", err)
	}
}

func TestADryRunReturnsTheTimelineAndChangesNothing(t *testing.T) {
	e, rec := scenarioEngine(t, blockAndClear())
	tick(t, e, 3, time.Second)
	published := len(rec.states)
	plan, err := e.RunScenario("block-and-clear", true)
	if err != nil {
		t.Fatal(err)
	}
	eq(t, "applied", plan.Applied, false)
	eq(t, "run id", plan.RunID, "")
	eq(t, "can start", plan.CanStart, true)
	eq(t, "active run", plan.ActiveRunID, "")
	eq(t, "starts at", plan.StartsAt, e.Now())
	eq(t, "timeline length", len(plan.Timeline), 2)
	eq(t, "step 1 at", plan.Timeline[0].At, e.Now().Add(5*time.Second))
	eq(t, "step 1 seconds", plan.Timeline[0].Step.AtSeconds, 5.0)
	eq(t, "step 2 at", plan.Timeline[1].At, e.Now().Add(25*time.Second))
	eq(t, "step 2 op", plan.Timeline[1].Step.Op, StepClearFault)
	tick(t, e, 40, time.Second)
	eq(t, "active faults", len(e.ActiveFaults()), 0)
	eq(t, "causes", len(e.Causes("R1")), 0)
	for _, s := range rec.states[published:] {
		eq(t, "errors the dry run caused", len(s.Errors), 0)
	}
	if _, err := e.ScenarioResult("run-1"); !errors.Is(err, ErrUnknownRun) {
		t.Fatalf("a dry run created a run: %v", err)
	}
}

func TestRunScenarioRefusesAnUnknownScenario(t *testing.T) {
	e, _ := scenarioEngine(t, blockAndClear())
	for _, dry := range []bool{true, false} {
		if _, err := e.RunScenario("nope", dry); !errors.Is(err, ErrUnknownScenario) {
			t.Fatalf("dry=%v: err = %v, want ErrUnknownScenario", dry, err)
		}
	}
}

func TestARunBlocksARobotAndRecordsWhatTheEmulatorObserved(t *testing.T) {
	e, _ := scenarioEngine(t, blockAndClear())
	tick(t, e, 3, time.Second)
	started := e.Now()
	id := startRun(t, e, "block-and-clear")

	r := result(t, e, id)
	eq(t, "status before the first tick", r.Status, RunPending)
	eq(t, "steps listed up front", len(r.Steps), 2)
	eq(t, "step 1 executed", r.Steps[0].Executed, false)
	eq(t, "started at", r.StartedAt, started)
	if r.Verdict != nil {
		t.Fatalf("a pending run has a verdict: %+v", r.Verdict)
	}
	tick(t, e, 4, time.Second)
	r = result(t, e, id)
	eq(t, "status before the first step", [2]any{r.Status, r.Steps[0].Executed}, [2]any{RunRunning, false})
	tick(t, e, 1, time.Second) // 5 s into the run: the block
	errs := e.Robots()[0].Errors
	eq(t, "errors of the blocked robot", len(errs), 1)
	eq(t, "error type", errs[0].Type, robot.ErrRobotBlocked)
	tick(t, e, 25, time.Second)

	r = result(t, e, id)
	eq(t, "status", r.Status, RunDone)
	eq(t, "finished at", r.FinishedAt, started.Add(25*time.Second))
	eq(t, "elapsed", r.ElapsedSeconds, 25.0)
	if r.Verdict == nil || !r.Verdict.Pass || len(r.Verdict.Reasons) != 0 {
		t.Fatalf("verdict = %+v", r.Verdict)
	}
	checkRunSteps(t, r, started)
	checkRunTransitions(t, r, started)
	checkRunFault(t, r, id)
	eq(t, "interventions", len(r.Interventions), 0)
	eq(t, "truncated", r.Truncated, false)
	// the ground truth names the scenario step
	c := e.Causes("R1")
	eq(t, "causes", len(c), 1)
	eq(t, "cause source", c[0].Source, r.Faults[0].InjectedBy)
	eq(t, "cause active", c[0].Active, false)
}

func checkRunSteps(t *testing.T, r RunResult, started time.Time) {
	t.Helper()
	for i, want := range []struct {
		at float64
		op string
	}{{5, StepInjectFault}, {25, StepClearFault}} {
		s := r.Steps[i]
		eq(t, "step executed", [5]any{s.Executed, s.ExecutedAtSeconds, s.Step.Op, s.Error, s.Changed}, [5]any{true, want.at, want.op, "", true})
		eq(t, "step executed at", s.ExecutedAt, started.Add(time.Duration(want.at)*time.Second))
	}
}

func checkRunTransitions(t *testing.T, r RunResult, started time.Time) {
	t.Helper()
	eq(t, "transitions", len(r.Transitions), 2)
	tr := r.Transitions[0]
	eq(t, "transition 1", [5]any{tr.Subject, tr.ID, tr.From, tr.To, tr.AtSeconds}, [5]any{SubjectRobot, "R1", "IDLE", "ERROR:ROBOT_BLOCKED", 5.0})
	tr = r.Transitions[1]
	eq(t, "transition 2", [3]any{tr.From, tr.To, tr.AtSeconds}, [3]any{"ERROR:ROBOT_BLOCKED", "IDLE", 25.0})
	eq(t, "transition 2 at", tr.At, started.Add(25*time.Second))
}

func checkRunFault(t *testing.T, r RunResult, id string) {
	t.Helper()
	eq(t, "faults", len(r.Faults), 1)
	f := r.Faults[0]
	eq(t, "fault kind", f.Fault.Kind, FaultRobotBlocked)
	eq(t, "effect", [3]any{f.EffectRequired, f.EffectObserved, f.EffectObservedAtSeconds}, [3]any{true, true, 5.0})
	eq(t, "cleared and recovered", [3]any{f.Cleared, f.Recovered, f.RecoveredAtSeconds}, [3]any{true, true, 25.0})
	eq(t, "time to recovery", [3]any{f.InjectedAtSeconds, f.TimeToRecoverySeconds, f.RecoveryLagSeconds}, [3]any{5.0, 20.0, 0.0})
	eq(t, "injected by", f.InjectedBy, Source{Kind: SourceScenario, Scenario: "block-and-clear", RunID: id, Step: 1})
	eq(t, "cleared by", f.ClearedBy, Source{Kind: SourceScenario, Scenario: "block-and-clear", RunID: id, Step: 2})
}

func TestOnlyOneRunAtATime(t *testing.T) {
	e, _ := scenarioEngine(t, blockAndClear())
	id := startRun(t, e, "block-and-clear")
	for _, dry := range []bool{false, true} {
		plan, err := e.RunScenario("block-and-clear", dry)
		if dry {
			if err != nil || plan.CanStart || plan.ActiveRunID != id || plan.Applied {
				t.Fatalf("a dry run beside a running one: plan %+v, err %v (it reports, it does not fail)", plan, err)
			}
			continue
		}
		if !errors.Is(err, ErrScenarioRunning) || !strings.Contains(err.Error(), id) {
			t.Fatalf("a second run: err = %v, want ErrScenarioRunning naming %s", err, id)
		}
	}
	tick(t, e, 30, time.Second)
	if r := result(t, e, id); r.Status != RunDone {
		t.Fatalf("status = %s", r.Status)
	}
	second := startRun(t, e, "block-and-clear")
	if second == id {
		t.Fatal("a second run reused the run id")
	}
}

func TestTheSameScenarioWithTheSameSeedAndTickGivesTheSameResult(t *testing.T) {
	run := func(dt time.Duration) RunResult {
		sc := blockAndClear()
		sc.Steps = append(sc.Steps, ScenarioStepSpec{AtSimSeconds: f64(30), Kind: "inject_fault", FaultKind: "ASRS_UNIT", Target: "ASRS1", Aisle: 1},
			ScenarioStepSpec{AtSimSeconds: f64(40), Kind: "clear_fault", FaultKind: "ASRS_UNIT", Target: "ASRS1", Aisle: 1})
		e, _ := scenarioEngine(t, sc)
		if err := e.HandleOrder(context.Background(), "R1", longOrder("o1", 100)); err != nil {
			t.Fatal(err)
		}
		id := startRun(t, e, "block-and-clear")
		tick(t, e, int(60*time.Second/dt), dt)
		return result(t, e, id)
	}
	a, b := run(time.Second), run(time.Second)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("two runs of one scenario differ:\n%+v\n%+v", a, b)
	}
	if a.Status != RunDone || len(a.Faults) != 2 {
		t.Fatalf("result = %+v", a)
	}
	// a finer tick moves the timestamps by at most one tick, never the structure
	c := run(100 * time.Millisecond)
	if len(c.Transitions) != len(a.Transitions) || len(c.Faults) != 2 || c.Faults[0].TimeToRecoverySeconds != 20 {
		t.Fatalf("100 ms tick = %+v", c)
	}
}

func TestARobotThatWasDrivingRecoversWhenItDrivesAgain(t *testing.T) {
	e, _ := scenarioEngine(t, ScenarioSpec{Name: "stop-and-go", Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(5), Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
		{AtSimSeconds: f64(15), Kind: "clear_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
	}})
	if err := e.HandleOrder(context.Background(), "R1", longOrder("o1", 100)); err != nil {
		t.Fatal(err)
	}
	tick(t, e, 1, time.Second) // the robot is on its way when the run starts
	id := startRun(t, e, "stop-and-go")
	tick(t, e, 20, time.Second)
	r := result(t, e, id)
	if r.Status != RunDone || !r.Verdict.Pass {
		t.Fatalf("result = %+v", r)
	}
	var got []string
	for _, tr := range r.Transitions {
		got = append(got, tr.From+">"+tr.To)
	}
	if want := []string{"DRIVING>ERROR:ROBOT_BLOCKED", "ERROR:ROBOT_BLOCKED>DRIVING"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("transitions = %v, want %v", got, want)
	}
	if f := r.Faults[0]; f.TimeToRecoverySeconds != 10 || f.RecoveredAtSeconds != 15 {
		t.Fatalf("fault = %+v", f)
	}
}

// A protective-field violation is observed as its own state (not an error),
// shows its effect the tick it is injected, and recovers when the robot drives again.
func TestARunViolatesAProtectiveFieldAndRecoversWhenCleared(t *testing.T) {
	e, _ := scenarioEngine(t, ScenarioSpec{Name: "field-violation", Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(5), Kind: "inject_fault", FaultKind: "ROBOT_FIELD_VIOLATION", Target: "R1"},
		{AtSimSeconds: f64(15), Kind: "clear_fault", FaultKind: "ROBOT_FIELD_VIOLATION", Target: "R1"},
	}})
	if err := e.HandleOrder(context.Background(), "R1", longOrder("o1", 100)); err != nil {
		t.Fatal(err)
	}
	tick(t, e, 1, time.Second) // the robot is on its way when the run starts
	id := startRun(t, e, "field-violation")
	tick(t, e, 10, time.Second) // 11 s into the run: held at 5 m since the injection
	if s := e.Robots()[0]; !s.FieldViolation || s.Driving || s.Position.X != 5 || len(s.Errors) != 0 {
		t.Fatalf("violated robot = %+v", s)
	}
	tick(t, e, 10, time.Second)
	r := result(t, e, id)
	if r.Status != RunDone || !r.Verdict.Pass {
		t.Fatalf("result = %+v", r)
	}
	var got []string
	for _, tr := range r.Transitions {
		got = append(got, tr.From+">"+tr.To)
	}
	if want := []string{"DRIVING>SAFETY:FIELD_VIOLATION", "SAFETY:FIELD_VIOLATION>DRIVING"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("transitions = %v, want %v", got, want)
	}
	eq(t, "elapsed", r.ElapsedSeconds, 15.0)
	f := r.Faults[0]
	eq(t, "fault kind", f.Fault.Kind, FaultRobotFieldViolation)
	eq(t, "effect", [3]any{f.EffectRequired, f.EffectObserved, f.EffectObservedAtSeconds}, [3]any{true, true, 5.0})
	eq(t, "recovered", [3]any{f.Cleared, f.Recovered, f.RecoveredAtSeconds}, [3]any{true, true, 15.0})
	eq(t, "time to recovery", f.TimeToRecoverySeconds, 10.0)
}

// The violation has a label of its own (never ERROR:, which lists errors[]), and
// a robot that also reports an error keeps that label (ADR 0009).
func TestRobotLabelNamesAFieldViolationWithoutPretendingAnError(t *testing.T) {
	violated := robot.State{FieldViolation: true}
	if got := robotLabel(violated, false); got != "SAFETY:FIELD_VIOLATION" {
		t.Fatalf("label = %s", got)
	}
	violated.Errors = []robot.Error{{Type: robot.ErrRobotBlocked, Level: robot.LevelCritical}}
	if got := robotLabel(violated, false); got != "ERROR:ROBOT_BLOCKED" {
		t.Fatalf("label of a blocked and violated robot = %s, want the error to keep precedence", got)
	}
	if got := robotLabel(robot.State{FieldViolation: true}, true); got != "DISCONNECTED" {
		t.Fatalf("label = %s", got)
	}
}

func TestOrdersReceivedAreCountedPerRobotWhileARunIsOpen(t *testing.T) {
	e, _ := scenarioEngine(t, ScenarioSpec{Name: "drop-off", Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(2), Kind: "inject_fault", FaultKind: "ROBOT_DISCONNECT", Target: "R1"},
		{AtSimSeconds: f64(6), Kind: "clear_fault", FaultKind: "ROBOT_DISCONNECT", Target: "R1"},
	}})
	ctx := context.Background()
	id := startRun(t, e, "drop-off")
	if err := e.HandleOrder(ctx, "R1", longOrder("early", 50)); err != nil {
		t.Fatal(err)
	}
	tick(t, e, 3, time.Second)
	eq(t, "order to a disconnected robot", errors.Is(e.HandleOrder(ctx, "R1", longOrder("lost", 50)), ErrRobotDisconnected), true)
	eq(t, "order to an unknown robot", errors.Is(e.HandleOrder(ctx, "R9", longOrder("nobody", 50)), ErrUnknownRobot), true)
	tick(t, e, 10, time.Second)
	_ = e.HandleOrder(ctx, "R1", longOrder("after", 50)) // the run is done: not counted

	r := result(t, e, id)
	eq(t, "robots listed", len(r.Orders), 1)
	eq(t, "robot", r.Orders[0].Serial, "R1")
	eq(t, "orders of R1", len(r.Orders[0].Orders), 2)
	first, second := r.Orders[0].Orders[0], r.Orders[0].Orders[1]
	eq(t, "first order", [3]any{first.OrderID, first.Outcome, first.AtSeconds}, [3]any{"early", OrderAccepted, 0.0})
	eq(t, "second order", [4]any{second.OrderID, second.Outcome, second.Reason, second.AtSeconds}, [4]any{"lost", OrderRejected, "ROBOT_DISCONNECTED", 3.0})
	var seen []string
	for _, tr := range r.Transitions {
		seen = append(seen, tr.To)
	}
	eq(t, "transitions", seen, []string{"DRIVING", "DISCONNECTED", "DRIVING"})
	f := r.Faults[0]
	eq(t, "fault", [3]any{f.Fault.Kind, f.Recovered, f.TimeToRecoverySeconds}, [3]any{FaultRobotDisconnect, true, 4.0})
}

func TestARejectedOrderNamesTheRobotsOwnReason(t *testing.T) {
	e, _ := scenarioEngine(t, blockAndClear())
	ctx := context.Background()
	id := startRun(t, e, "block-and-clear")
	_ = e.HandleOrder(ctx, "R1", longOrder("o1", 50))
	tick(t, e, 1, time.Second)
	_ = e.HandleOrder(ctx, "R1", longOrder("o1", 60)) // same order id, update 0: refused by the robot
	r := result(t, e, id)
	got := r.Orders[0].Orders
	if len(got) != 2 || got[0].Outcome != OrderAccepted || got[1].Outcome != OrderRejected || got[1].Reason == "" {
		t.Fatalf("orders = %+v", got)
	}
}

func TestAnAsrsUnitFaultIsObservedAsATransitionOfTheUnit(t *testing.T) {
	e, _ := scenarioEngine(t, ScenarioSpec{Name: "hold-aisle", Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(3), Kind: "inject_fault", FaultKind: "ASRS_UNIT", Target: "ASRS1", Aisle: 1},
		{AtSimSeconds: f64(9), Kind: "clear_fault", FaultKind: "ASRS_UNIT", Target: "ASRS1", Aisle: 1},
	}})
	id := startRun(t, e, "hold-aisle")
	tick(t, e, 12, time.Second)
	r := result(t, e, id)
	if r.Status != RunDone || !r.Verdict.Pass || len(r.Transitions) != 2 {
		t.Fatalf("result = %+v", r)
	}
	if tr := r.Transitions[0]; tr.Subject != SubjectAsrsUnit || tr.ID != "ASRS1/A1" || tr.From != "IDLE" || tr.To != "HELD" || tr.AtSeconds != 3 {
		t.Fatalf("transition = %+v", tr)
	}
	if tr := r.Transitions[1]; tr.From != "HELD" || tr.To != "IDLE" || tr.AtSeconds != 9 {
		t.Fatalf("transition = %+v", tr)
	}
	if f := r.Faults[0]; !f.EffectObserved || !f.Recovered || f.TimeToRecoverySeconds != 6 {
		t.Fatalf("fault = %+v", f)
	}
}

func TestANoReadIsObservedOnlyWhenAContainerArrivesAndIsNotRequiredForThePass(t *testing.T) {
	sc := ScenarioSpec{Name: "no-read", Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(1), Kind: "inject_fault", FaultKind: "ASRS_NO_READ", Target: "ASRS1", Port: "OUT1"},
		{AtSimSeconds: f64(20), Kind: "clear_fault", FaultKind: "ASRS_NO_READ", Target: "ASRS1", Port: "OUT1"},
	}}
	// without traffic nothing arrives: the run still passes, the effect is not observed
	e, _ := scenarioEngine(t, sc)
	id := startRun(t, e, "no-read")
	tick(t, e, 25, time.Second)
	r := result(t, e, id)
	if f := r.Faults[0]; f.EffectRequired || f.EffectObserved || !f.Recovered || !r.Verdict.Pass {
		t.Fatalf("no traffic: fault %+v verdict %+v", f, r.Verdict)
	}
	// with a retrieve, the arrival without a container id is the observation
	e, _ = scenarioEngine(t, sc)
	if err := e.Seed("ASRS1", asrs.Position{Aisle: 1, Level: 1, Slot: 1, Depth: 1}, "C1"); err != nil {
		t.Fatal(err)
	}
	id = startRun(t, e, "no-read")
	tick(t, e, 2, time.Second)
	job := asrs.Job{ID: "J1", Kind: asrs.KindRetrieve, ContainerID: "C1", Port: "OUT1", From: asrs.Position{Aisle: 1, Level: 1, Slot: 1, Depth: 1}}
	if err := e.SubmitJob("ASRS1", job); err != nil {
		t.Fatal(err)
	}
	tick(t, e, 25, time.Second)
	if f := result(t, e, id).Faults[0]; !f.EffectObserved || f.EffectObservedAtSeconds < 2 {
		t.Fatalf("with a retrieve: fault %+v", f)
	}
}

func TestAFaultThatIsNeverClearedDoesNotFailTheRunButIsReported(t *testing.T) {
	e, _ := scenarioEngine(t, ScenarioSpec{Name: "stay-blocked", Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(2), Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
	}})
	id := startRun(t, e, "stay-blocked")
	tick(t, e, 5, time.Second)
	r := result(t, e, id)
	if r.Status != RunDone || !r.Verdict.Pass {
		t.Fatalf("result = %+v", r)
	}
	if f := r.Faults[0]; f.Cleared || f.Recovered || !f.EffectObserved {
		t.Fatalf("fault = %+v", f)
	}
	if len(e.ActiveFaults()) != 1 {
		t.Fatal("the run must leave the fault on: the scenario said so")
	}
}

func TestAFaultThatDoesNotRecoverFailsTheRunAfterTheSettleTime(t *testing.T) {
	// clearing ROBOT_BATTERY drops the record only: the robot has to be recharged
	e, _ := scenarioEngine(t, ScenarioSpec{Name: "flat-battery", SettleSeconds: f64(10), Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(1), Kind: "inject_fault", FaultKind: "ROBOT_BATTERY", Target: "R1", Value: f64(4)},
		{AtSimSeconds: f64(5), Kind: "clear_fault", FaultKind: "ROBOT_BATTERY", Target: "R1"},
	}})
	id := startRun(t, e, "flat-battery")
	tick(t, e, 14, time.Second)
	if r := result(t, e, id); r.Status != RunRunning {
		t.Fatalf("the run ended before its settle time: %+v", r)
	}
	tick(t, e, 2, time.Second)
	r := result(t, e, id)
	if r.Status != RunDone || r.Verdict.Pass || r.ElapsedSeconds != 15 || len(r.Verdict.Reasons) != 1 ||
		!strings.Contains(r.Verdict.Reasons[0], "ROBOT_BATTERY") || !strings.Contains(r.Verdict.Reasons[0], "did not recover") {
		t.Fatalf("result = %+v", r)
	}
	if f := r.Faults[0]; !f.EffectObserved || f.Recovered {
		t.Fatalf("fault = %+v", f)
	}
}

func TestABatteryFaultRecoversWhenTheControlSideRechargesTheRobot(t *testing.T) {
	e, _ := scenarioEngine(t, ScenarioSpec{Name: "flat-battery", Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(1), Kind: "inject_fault", FaultKind: "ROBOT_BATTERY", Target: "R1", Value: f64(4)},
		{AtSimSeconds: f64(5), Kind: "clear_fault", FaultKind: "ROBOT_BATTERY", Target: "R1"},
	}})
	id := startRun(t, e, "flat-battery")
	tick(t, e, 6, time.Second)
	// the system under test sends the robot to charge (an instant action over MQTT)
	if err := e.HandleInstantActions(context.Background(), "R1", []robot.Action{{ID: "c1", Type: "startCharging"}}); err != nil {
		t.Fatal(err)
	}
	tick(t, e, 3, time.Second)
	r := result(t, e, id)
	if r.Status != RunDone || !r.Verdict.Pass || !r.Faults[0].Recovered {
		t.Fatalf("result = %+v", r)
	}
	if got := r.Transitions[len(r.Transitions)-1]; got.To != "CHARGING" {
		t.Fatalf("transitions = %+v", r.Transitions)
	}
}

// failingPublisher refuses the connection message a ROBOT_DISCONNECT sends.
type failingPublisher struct{ recorder }

func (p *failingPublisher) PublishConnection(context.Context, string, string, string, time.Time) error {
	return errors.New("broker down")
}

func TestAStepThatCannotBePublishedIsRecordedAndFailsTheVerdict(t *testing.T) {
	w := worldWith(ScenarioSpec{Name: "drop", Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(1), Kind: "inject_fault", FaultKind: "ROBOT_DISCONNECT", Target: "R1"},
	}})
	clock, robots, systems, nodes, err := w.Build(testStart)
	if err != nil {
		t.Fatal(err)
	}
	pub := &failingPublisher{}
	e := New(clock, robots, systems, nodes, pub, pub)
	e.Configure(w, 1)
	id := startRun(t, e, "drop")
	tick(t, e, 5, time.Second)
	r := result(t, e, id)
	if r.Status != RunDone || r.Verdict.Pass || r.Steps[0].Error == "" || !strings.Contains(r.Verdict.Reasons[0], "step 1") {
		t.Fatalf("result = %+v", r)
	}
	if r.Steps[0].Changed != true {
		t.Fatalf("the world did change: %+v", r.Steps[0])
	}
}

func TestAManualChangeDuringARunIsAnInterventionAndAManualClearEndsTheFault(t *testing.T) {
	e, _ := scenarioEngine(t, blockAndClear())
	id := startRun(t, e, "block-and-clear")
	tick(t, e, 6, time.Second)
	ctx := context.Background()
	if _, err := e.ApplyFault(ctx, Fault{Kind: FaultRobotDisconnect, Target: "R1", Active: true}, false); err != nil {
		t.Fatal(err)
	}
	if err := e.InjectFault(ctx, Fault{Kind: FaultRobotBlocked, Target: "R1"}); err != nil { // a person clears the scenario's block
		t.Fatal(err)
	}
	tick(t, e, 25, time.Second)
	r := result(t, e, id)
	if len(r.Interventions) != 2 || r.Interventions[0].Source != (Source{Kind: SourceManual, Via: ViaMCP}) || r.Interventions[0].Op != StepInjectFault ||
		r.Interventions[1].Source.Via != ViaAdminAPI || r.Interventions[1].Op != StepClearFault || r.Interventions[0].AtSeconds != 6 {
		t.Fatalf("interventions = %+v", r.Interventions)
	}
	f := r.Faults[0]
	if !f.Cleared || f.ClearedAtSeconds != 6 || f.ClearedBy.Kind != SourceManual || !f.Recovered {
		t.Fatalf("fault = %+v", f)
	}
	if len(r.Faults) != 1 {
		t.Fatalf("a manual fault is not one of the scenario's: %+v", r.Faults)
	}
}

func TestTheHistoryIsBoundedAndTheNewestRunsAreKept(t *testing.T) {
	e, _ := scenarioEngine(t, ScenarioSpec{Name: "quick", Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
		{AtSimSeconds: f64(0), Kind: "clear_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
	}})
	e.SetScenarioHistory(3)
	var ids []string
	for range 5 {
		ids = append(ids, startRun(t, e, "quick"))
		tick(t, e, 3, time.Second)
	}
	for _, old := range ids[:2] {
		if _, err := e.ScenarioResult(old); !errors.Is(err, ErrUnknownRun) {
			t.Fatalf("%s should have left the history: %v", old, err)
		}
	}
	for _, kept := range ids[2:] {
		if r := result(t, e, kept); r.Status != RunDone {
			t.Fatalf("%s = %+v", kept, r)
		}
	}
	if got := e.ScenarioRuns(); len(got) != 3 || got[0].ID != ids[4] || got[0].Scenario != "quick" || got[0].Status != RunDone {
		t.Fatalf("runs = %+v, want the three newest, newest first", got)
	}
}

func TestTheDefaultHistoryIsTwentyRuns(t *testing.T) {
	e, _ := scenarioEngine(t, ScenarioSpec{Name: "quick", Steps: []ScenarioStepSpec{{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"}}})
	for range DefaultScenarioHistory + 5 {
		startRun(t, e, "quick")
		tick(t, e, 2, time.Second)
	}
	if got := len(e.ScenarioRuns()); got != DefaultScenarioHistory {
		t.Fatalf("history = %d runs, want %d", got, DefaultScenarioHistory)
	}
	e.SetScenarioHistory(0) // not a limit: the default stays
	if got := len(e.ScenarioRuns()); got != DefaultScenarioHistory {
		t.Fatalf("history = %d runs", got)
	}
}

func TestResetWorldDiscardsTheRunsAndTheRunningOne(t *testing.T) {
	e, _ := scenarioEngine(t, blockAndClear())
	done := startRun(t, e, "block-and-clear")
	tick(t, e, 30, time.Second)
	running := startRun(t, e, "block-and-clear")
	tick(t, e, 6, time.Second)

	plan, err := e.ResetWorld(context.Background(), true)
	if err != nil || plan.RunsDiscarded != 2 || plan.RunAborted != running {
		t.Fatalf("dry plan = %+v, %v", plan, err)
	}
	if _, err := e.ScenarioResult(done); err != nil {
		t.Fatal("a dry reset dropped a result")
	}
	plan, err = e.ResetWorld(context.Background(), false)
	if err != nil || plan.RunsDiscarded != 2 || plan.RunAborted != running {
		t.Fatalf("plan = %+v, %v", plan, err)
	}
	for _, id := range []string{done, running} {
		if _, err := e.ScenarioResult(id); !errors.Is(err, ErrUnknownRun) {
			t.Fatalf("%s survived the reset: %v", id, err)
		}
	}
	next := startRun(t, e, "block-and-clear") // a new run is possible at once, with a fresh id
	if next == done || next == running {
		t.Fatalf("run id %s was reused", next)
	}
	tick(t, e, 30, time.Second)
	if r := result(t, e, next); r.Status != RunDone || !r.Verdict.Pass {
		t.Fatalf("the run after a reset = %+v", r)
	}
}

func TestAnObservationListIsBounded(t *testing.T) {
	steps := []ScenarioStepSpec{
		{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
		{AtSimSeconds: f64(3000), Kind: "clear_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
	}
	e, _ := scenarioEngine(t, ScenarioSpec{Name: "flap", Steps: steps})
	id := startRun(t, e, "flap")
	ctx := context.Background()
	for i := range MaxObservations + 50 {
		_, _ = e.ApplyFault(ctx, Fault{Kind: FaultRobotDisconnect, Target: "R1", Active: i%2 == 0}, false)
		tick(t, e, 1, time.Second)
	}
	r := result(t, e, id)
	if len(r.Transitions) > MaxObservations || len(r.Interventions) > MaxObservations || !r.Truncated {
		t.Fatalf("transitions %d, interventions %d, truncated %v", len(r.Transitions), len(r.Interventions), r.Truncated)
	}
}

func TestAResultIsACopy(t *testing.T) {
	e, _ := scenarioEngine(t, blockAndClear())
	id := startRun(t, e, "block-and-clear")
	tick(t, e, 30, time.Second)
	r := result(t, e, id)
	r.Steps[0].Error, r.Transitions[0].To = "tampered", "tampered"
	r.Verdict.Reasons = append(r.Verdict.Reasons, "tampered")
	again := result(t, e, id)
	if again.Steps[0].Error != "" || again.Transitions[0].To == "tampered" || len(again.Verdict.Reasons) != 0 {
		t.Fatal("a caller changed the engine's record through a result")
	}
}

func TestAStepErrorKeepsTheEnginesOwnRefusalsAndHidesTheRest(t *testing.T) {
	eq(t, "unknown robot", stepError(fmt.Errorf("%w: R9", ErrUnknownRobot)), "unknown robot: R9")
	eq(t, "unknown asrs", stepError(fmt.Errorf("%w: A9", ErrUnknownAsrs)), "unknown asrs: A9")
	eq(t, "a PLC refusal", stepError(&asrs.RejectError{Reason: asrs.ReasonInvalidPosition}), asrs.ReasonInvalidPosition)
	if got := stepError(errors.New("dial tcp 10.0.0.7:1883: refused")); strings.Contains(got, "10.0.0.7") {
		t.Fatalf("a broker address leaked into a result: %q", got)
	}
}

func TestADescriptionNamesTheFaultTargetAndItsParameter(t *testing.T) {
	eq(t, "robot", describe(Fault{Kind: FaultRobotBlocked, Target: "R1"}), "ROBOT_BLOCKED on R1")
	eq(t, "unit", describe(Fault{Kind: FaultAsrsUnit, Target: "ASRS1", Aisle: 2}), "ASRS_UNIT on ASRS1 aisle 2")
	eq(t, "no-read", describe(Fault{Kind: FaultAsrsNoRead, Target: "ASRS1", Port: "OUT1"}), "ASRS_NO_READ on ASRS1 port OUT1")
	eq(t, "no steps", Scenario{}.DurationSeconds(), 0.0)
}
