package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// Scenario runs and what the emulator observed in them (EE-F1, ADR 0008).
//
// A run is driven by the simulated clock and nothing else: Step fires every
// step that is due and then looks at the world. Everything a result reports is
// something this engine saw itself: the orders that reached HandleOrder, the
// states its robots and AS/RS units were in, the faults it injected and cleared
// and when each fault's effect and recovery showed. No sibling is asked.
// Results live in memory, bounded, and ResetWorld drops them.

type faultTrack struct {
	FaultOutcome
	hadWork bool // the robot was driving when a ROBOT_BLOCKED or ROBOT_FIELD_VIOLATION hit it
}

type scenarioRun struct {
	id          string
	sc          Scenario
	status      RunStatus
	started     time.Time
	finished    time.Time
	steps       []StepResult
	next        int
	lastStepAt  time.Time
	serials     []string
	orders      map[string][]OrderObservation
	nOrders     int
	transitions []Transition
	labels      map[string]string
	tracks      []*faultTrack
	interv      []Intervention
	verdict     *Verdict
	truncated   bool
}

// scenarioState is the engine's whole scenario memory: bounded, in memory, and
// dropped by ResetWorld.
type scenarioState struct {
	runs   []*scenarioRun // oldest first
	active *scenarioRun
	seq    int // run ids are never reused, not even after a reset
	limit  int
}

func (s *scenarioState) history() int {
	if s.limit < 1 {
		return DefaultScenarioHistory
	}
	return s.limit
}

// SetScenarioHistory sets how many runs are kept (SCENARIO_HISTORY). A value
// below 1 keeps the default; one above MaxScenarioHistory is cut to it.
func (e *Engine) SetScenarioHistory(n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.scn.limit = min(n, MaxScenarioHistory)
	e.trimHistoryLocked()
}

func (e *Engine) trimHistoryLocked() {
	if over := len(e.scn.runs) - e.scn.history(); over > 0 {
		e.scn.runs = slices.Clone(e.scn.runs[over:]) // the active run is the newest, so it stays
	}
}

func (e *Engine) scenariosLocked() ([]Scenario, error) {
	if !e.hasWorld {
		return nil, ErrNoWorld
	}
	return e.world.CompileScenarios()
}

// Scenarios lists the scenarios the world file declares, in file order.
func (e *Engine) Scenarios() ([]Scenario, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.scenariosLocked()
}

// RunScenario starts a named scenario, or with dryRun returns the exact
// timeline it would execute and changes nothing. One run at a time: a second
// real call is ErrScenarioRunning (a dry run beside a running one answers with
// CanStart false and the run in the way). The run starts at the current
// simulated time; a step is due at that time plus its offset and fires on the
// first tick at or after it.
func (e *Engine) RunScenario(name string, dryRun bool) (RunPlan, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	scs, err := e.scenariosLocked()
	if err != nil {
		return RunPlan{}, err
	}
	i := slices.IndexFunc(scs, func(s Scenario) bool { return s.Name == name })
	if i < 0 {
		return RunPlan{}, fmt.Errorf("%w: %s", ErrUnknownScenario, name)
	}
	sc, now := scs[i], e.clock.Now()
	plan := RunPlan{Scenario: sc, StartsAt: now, CanStart: e.scn.active == nil}
	for _, st := range sc.Steps {
		plan.Timeline = append(plan.Timeline, PlannedStep{Step: st, At: now.Add(st.at())})
	}
	if e.scn.active != nil {
		plan.ActiveRunID = e.scn.active.id
		if !dryRun {
			return plan, fmt.Errorf("%w: %s is %s", ErrScenarioRunning, e.scn.active.id, e.scn.active.status)
		}
	}
	if dryRun {
		return plan, nil
	}
	e.scn.seq++
	run := &scenarioRun{id: fmt.Sprintf("run-%d", e.scn.seq), sc: sc, status: RunPending, started: now,
		orders: map[string][]OrderObservation{}, serials: slices.Clone(e.serials)}
	for _, st := range sc.Steps {
		run.steps = append(run.steps, StepResult{Step: st})
	}
	run.labels = e.labelsLocked()
	e.scn.runs = append(e.scn.runs, run)
	e.scn.active = run
	e.trimHistoryLocked()
	plan.Applied, plan.RunID = true, run.id
	return plan, nil
}

// ScenarioResult returns the result of a run: pending, running or done. A run
// that left the history, or that a reset dropped, is ErrUnknownRun.
func (e *Engine) ScenarioResult(id string) (RunResult, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range e.scn.runs {
		if r.id == id {
			return e.resultLocked(r), nil
		}
	}
	return RunResult{}, fmt.Errorf("%w: %s", ErrUnknownRun, id)
}

// ScenarioRuns lists the history, newest first.
func (e *Engine) ScenarioRuns() []RunSummary {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]RunSummary, 0, len(e.scn.runs))
	for i := len(e.scn.runs) - 1; i >= 0; i-- {
		r := e.scn.runs[i]
		out = append(out, RunSummary{ID: r.id, Scenario: r.sc.Name, Status: r.status, StartedAt: r.started})
	}
	return out
}

func (e *Engine) resultLocked(r *scenarioRun) RunResult {
	res := RunResult{ID: r.id, Scenario: r.sc, Status: r.status, StartedAt: r.started, FinishedAt: r.finished,
		Steps: slices.Clone(r.steps), Transitions: slices.Clone(r.transitions), Interventions: slices.Clone(r.interv), Truncated: r.truncated}
	res.Scenario.Steps = slices.Clone(r.sc.Steps)
	end := e.clock.Now()
	if r.status == RunDone {
		end = r.finished
	}
	res.ElapsedSeconds = end.Sub(r.started).Seconds()
	for _, s := range r.serials {
		res.Orders = append(res.Orders, RobotOrders{Serial: s, Orders: slices.Clone(r.orders[s])})
	}
	for _, t := range r.tracks {
		res.Faults = append(res.Faults, t.FaultOutcome)
	}
	if r.verdict != nil {
		res.Verdict = &Verdict{Pass: r.verdict.Pass, Reasons: slices.Clone(r.verdict.Reasons)}
	}
	return res
}

// dropRunsLocked is ResetWorld's part: the history goes, the id counter stays.
func (e *Engine) dropRunsLocked() {
	e.scn.runs, e.scn.active = nil, nil
}

// --- driving a run: called by Step ---------------------------------------------

// runDueStepsLocked fires every step of the active run whose time has come. It
// runs right after the clock advanced and before the robots tick, so a fault
// shows in the state of the very tick it was injected on.
func (e *Engine) runDueStepsLocked(ctx context.Context, now time.Time) {
	run := e.scn.active
	if run == nil {
		return
	}
	run.status = RunRunning
	for run.next < len(run.sc.Steps) {
		st := run.sc.Steps[run.next]
		if now.Sub(run.started) < st.at() {
			return
		}
		e.executeStepLocked(ctx, run, st, now)
		run.next++
		run.lastStepAt = now
	}
}

func (e *Engine) executeStepLocked(ctx context.Context, run *scenarioRun, st ScenarioStep, now time.Time) {
	rec := &run.steps[st.Step-1]
	rec.Executed, rec.ExecutedAt, rec.ExecutedAtSeconds = true, now, now.Sub(run.started).Seconds()
	ch, err := e.previewLocked(st.Fault)
	if err != nil {
		rec.Error = stepError(err)
		return
	}
	src := Source{Kind: SourceScenario, Scenario: run.sc.Name, RunID: run.id, Step: st.Step}
	ch, err = e.commitLocked(ctx, ch, src)
	rec.Changed = ch.Changed
	if err != nil {
		rec.Error = stepError(err)
	}
}

// stepError is what a result says about a step that failed: the engine's own
// typed refusals as they are, anything else (a broker address, say) generically.
func stepError(err error) string {
	var re *asrs.RejectError
	switch {
	case errors.Is(err, ErrUnknownRobot), errors.Is(err, ErrUnknownAsrs), errors.Is(err, ErrUnknownFaultKind), errors.As(err, &re):
		return err.Error()
	}
	return "the step ran but publishing its effect to the broker failed"
}

// observeFaultChange tells the open run about an accepted fault change: a
// scenario step opens a track, any clear closes the open track of that fault,
// and a manual change that changed something is an intervention.
func (e *Engine) observeFaultChange(f Fault, src Source, changed bool, now time.Time) {
	run := e.scn.active
	if run == nil {
		return
	}
	at := now.Sub(run.started).Seconds()
	switch {
	case !f.Active:
		if t := run.openTrack(f); t != nil {
			t.Cleared, t.ClearedBy, t.ClearedAt, t.ClearedAtSeconds = true, src, now, at
		}
	case src.Kind == SourceScenario && src.RunID == run.id && run.openTrack(f) == nil:
		run.tracks = append(run.tracks, &faultTrack{
			FaultOutcome: FaultOutcome{Fault: f, InjectedBy: src, InjectedAt: now, InjectedAtSeconds: at, EffectRequired: f.Kind != FaultAsrsNoRead},
			hadWork:      (f.Kind == FaultRobotBlocked || f.Kind == FaultRobotFieldViolation) && e.robots[f.Target].Snapshot().Driving,
		})
	}
	if src.Kind == SourceManual && changed {
		op := StepInjectFault
		if !f.Active {
			op = StepClearFault
		}
		if len(run.interv) >= MaxObservations {
			run.truncated = true
			return
		}
		run.interv = append(run.interv, Intervention{At: now, AtSeconds: at, Op: op, Fault: f, Source: src})
	}
}

func (r *scenarioRun) openTrack(f Fault) *faultTrack {
	for _, t := range r.tracks {
		if !t.Cleared && keyOf(t.Fault) == keyOf(f) {
			return t
		}
	}
	return nil
}

// noteOrderLocked counts an order that reached the emulator while a run is open.
func (e *Engine) noteOrderLocked(serial string, o robot.Order, err error, now time.Time) {
	run := e.scn.active
	if run == nil {
		return
	}
	obs := OrderObservation{At: now, AtSeconds: now.Sub(run.started).Seconds(), OrderID: o.ID, UpdateID: o.UpdateID, Outcome: OrderAccepted}
	var re *robot.RejectError
	switch {
	case errors.As(err, &re):
		obs.Outcome, obs.Reason = OrderRejected, re.Type
	case errors.Is(err, ErrRobotDisconnected):
		obs.Outcome, obs.Reason = OrderRejected, "ROBOT_DISCONNECTED"
	}
	if run.nOrders >= MaxObservations {
		run.truncated = true
		return
	}
	run.nOrders++
	run.orders[serial] = append(run.orders[serial], obs)
}
