package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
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

var (
	// ErrUnknownScenario: the world file declares no scenario of that name.
	ErrUnknownScenario = errors.New("unknown scenario")
	// ErrUnknownRun: no run of that id is in the history (never started, evicted or reset).
	ErrUnknownRun = errors.New("unknown scenario run")
	// ErrScenarioRunning: a run is in progress; one at a time.
	ErrScenarioRunning = errors.New("a scenario run is already in progress")
)

const (
	// DefaultScenarioHistory is how many runs are kept when SCENARIO_HISTORY is not set.
	DefaultScenarioHistory = 20
	// MaxScenarioHistory is the largest history that can be configured.
	MaxScenarioHistory = 1000
	// MaxObservations bounds each list of observations of one run (transitions,
	// orders and interventions); a longer list is cut and the result says so.
	MaxObservations = 500
)

// RunStatus is where a run is: accepted, firing and watching, or finished.
type RunStatus string

const (
	RunPending RunStatus = "pending" // accepted; no tick has seen it yet
	RunRunning RunStatus = "running"
	RunDone    RunStatus = "done"
)

// What a state transition is about.
const (
	SubjectRobot    = "robot"
	SubjectAsrsUnit = "asrs-unit"
)

// Outcomes of an order the emulator received.
const (
	OrderAccepted = "accepted"
	OrderRejected = "rejected"
)

// RunPlan is what RunScenario answers: with dryRun the exact timeline a run
// would execute (nothing changes), otherwise the run it started.
type RunPlan struct {
	Applied     bool
	RunID       string // set when Applied
	Scenario    Scenario
	StartsAt    time.Time // the simulated time the run starts at (now)
	Timeline    []PlannedStep
	CanStart    bool   // false while another run is in progress
	ActiveRunID string // the run in the way, if any
}

// PlannedStep is one step with the simulated time it would fire at.
type PlannedStep struct {
	Step ScenarioStep
	At   time.Time
}

// StepResult is one step of a run and, once it fired, what it did.
type StepResult struct {
	Step              ScenarioStep
	Executed          bool
	ExecutedAt        time.Time
	ExecutedAtSeconds float64 // since the start of the run
	Changed           bool    // the world changed (false: the fault was already in that state)
	Error             string  // empty when the step ran clean
}

// OrderObservation is one VDA 5050 order that reached the emulator.
type OrderObservation struct {
	At        time.Time
	AtSeconds float64
	OrderID   string
	UpdateID  uint32
	Outcome   string // OrderAccepted or OrderRejected
	Reason    string // why it was rejected: the robot's VDA 5050 error type, or ROBOT_DISCONNECTED
}

// RobotOrders is the orders one robot received during a run, in arrival order.
type RobotOrders struct {
	Serial string
	Orders []OrderObservation
}

// Transition is a change of state of a robot or of an AS/RS unit.
type Transition struct {
	At        time.Time
	AtSeconds float64
	Subject   string // SubjectRobot or SubjectAsrsUnit
	ID        string // the serial number, or "<asrsId>/<unitId>"
	From, To  string
}

// FaultOutcome follows one fault the scenario injected, from its injection to
// its recovery, in simulated time. Every *Seconds is relative to the start of the run.
type FaultOutcome struct {
	Fault             Fault
	InjectedBy        Source
	InjectedAt        time.Time
	InjectedAtSeconds float64

	// EffectRequired: the effect of this kind shows in a state the emulator
	// reads every tick. ASRS_NO_READ shows only when a container arrives.
	EffectRequired          bool
	EffectObserved          bool
	EffectObservedAt        time.Time
	EffectObservedAtSeconds float64

	Cleared          bool
	ClearedBy        Source
	ClearedAt        time.Time
	ClearedAtSeconds float64

	Recovered          bool
	RecoveredAt        time.Time
	RecoveredAtSeconds float64
	// TimeToRecoverySeconds is the outage the emulator saw: injection to recovery.
	TimeToRecoverySeconds float64
	// RecoveryLagSeconds is how long after the fault was cleared the world was
	// seen to have recovered (zero when it was at once).
	RecoveryLagSeconds float64
}

// Intervention is a manual change of a fault while a run was open: the result
// is then not the scenario's alone.
type Intervention struct {
	At        time.Time
	AtSeconds float64
	Op        string // StepInjectFault or StepClearFault
	Fault     Fault
	Source    Source
}

// Verdict is computed from the observations above and nothing else: every step
// ran, every fault whose effect can be read was seen to take effect, and every
// fault the scenario cleared was seen to recover.
type Verdict struct {
	Pass    bool
	Reasons []string // why it failed; empty when it passed
}

// RunResult is everything the emulator knows about a run.
type RunResult struct {
	ID             string
	Scenario       Scenario
	Status         RunStatus
	StartedAt      time.Time // the simulated time run_scenario was called
	FinishedAt     time.Time // zero until done
	ElapsedSeconds float64   // simulated seconds from the start to the finish (or to now)
	Steps          []StepResult
	Orders         []RobotOrders
	Transitions    []Transition
	Faults         []FaultOutcome
	Interventions  []Intervention
	Verdict        *Verdict // nil until done
	Truncated      bool     // a list hit MaxObservations
}

// RunSummary is one entry of the history.
type RunSummary struct {
	ID        string
	Scenario  string
	Status    RunStatus
	StartedAt time.Time
}

type faultTrack struct {
	FaultOutcome
	hadWork bool // the robot was driving when a ROBOT_BLOCKED hit it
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
			hadWork:      f.Kind == FaultRobotBlocked && e.robots[f.Target].Snapshot().Driving,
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

// --- watching a run: called by Step after the tick -----------------------------

// observeLocked looks at the world after a tick: it records the state
// transitions, follows each injected fault to its effect and its recovery, and
// ends the run once everything it watches is settled.
func (e *Engine) observeLocked(now time.Time, events map[string][]asrs.Event) {
	run := e.scn.active
	if run == nil {
		return
	}
	e.observeTransitions(run, now)
	for _, t := range run.tracks {
		e.observeTrack(run, t, now, events)
	}
	if run.next < len(run.sc.Steps) {
		return
	}
	settled := now.Sub(run.lastStepAt) >= secs(run.sc.SettleSeconds)
	if settled || run.resolved() {
		run.status, run.finished = RunDone, now
		run.verdict = run.judge()
		e.scn.active = nil
	}
}

func (e *Engine) observeTransitions(run *scenarioRun, now time.Time) {
	labels := e.labelsLocked()
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if run.labels[k] == labels[k] {
			continue
		}
		if len(run.transitions) >= MaxObservations {
			run.truncated = true
		} else {
			subject, id, _ := strings.Cut(k, "|")
			run.transitions = append(run.transitions, Transition{At: now, AtSeconds: now.Sub(run.started).Seconds(),
				Subject: subject, ID: id, From: run.labels[k], To: labels[k]})
		}
		run.labels[k] = labels[k]
	}
}

// labelsLocked names the state every robot and AS/RS unit is in, keyed
// "<subject>|<id>".
func (e *Engine) labelsLocked() map[string]string {
	out := map[string]string{}
	for _, s := range e.serials {
		out[SubjectRobot+"|"+s] = robotLabel(e.robots[s].Snapshot(), e.disconnected[s])
	}
	for _, id := range e.systemIDs {
		for _, u := range e.systems[id].Snapshot().Units {
			out[SubjectAsrsUnit+"|"+id+"/"+u.ID] = string(u.State)
		}
	}
	return out
}

// robotLabel is the one word for what a robot is doing: cut off from the broker,
// reporting an error (which ones), charging, driving, standing with work still
// released, or idle.
func robotLabel(s robot.State, disconnected bool) string {
	switch {
	case disconnected:
		return "DISCONNECTED"
	case len(s.Errors) > 0:
		types := map[string]bool{}
		for _, e := range s.Errors {
			types[e.Type] = true
		}
		names := make([]string, 0, len(types))
		for t := range types {
			names = append(names, t)
		}
		sort.Strings(names)
		return "ERROR:" + strings.Join(names, ",")
	case s.Charging:
		return "CHARGING"
	case s.Driving:
		return "DRIVING"
	case hasReleasedWork(s):
		return "WORKING"
	}
	return "IDLE"
}

func hasReleasedWork(s robot.State) bool {
	return slices.ContainsFunc(s.NodeStates, func(n robot.NodeState) bool { return n.Released })
}

func hasError(s robot.State, errType string) bool {
	return slices.ContainsFunc(s.Errors, func(e robot.Error) bool { return e.Type == errType })
}

// observeTrack reads, from the world as it is now, whether the fault shows and
// whether the world has recovered from it.
func (e *Engine) observeTrack(run *scenarioRun, t *faultTrack, now time.Time, events map[string][]asrs.Event) {
	shows, normal := e.faultReading(t.Fault, events)
	at := now.Sub(run.started).Seconds()
	if !t.EffectObserved && shows && !t.Cleared {
		t.EffectObserved, t.EffectObservedAt, t.EffectObservedAtSeconds = true, now, at
	}
	if t.Recovered || !e.recovered(t, normal) {
		return
	}
	t.Recovered, t.RecoveredAt, t.RecoveredAtSeconds = true, now, at
	t.TimeToRecoverySeconds = now.Sub(t.InjectedAt).Seconds()
	if t.Cleared {
		t.RecoveryLagSeconds = max(0, now.Sub(t.ClearedAt).Seconds())
	}
}

// recovered says whether the world is back to normal after the fault: what the
// kind disturbs reads normal again and, where the emulator itself ends the fault,
// it was cleared. A blocked robot that was driving must be driving again (or have
// nothing released left to do); a battery fault ends only when the system under
// test recharges the robot, whether or not the scenario cleared the record.
func (e *Engine) recovered(t *faultTrack, normal bool) bool {
	switch t.Fault.Kind {
	case FaultRobotBlocked:
		s := e.robots[t.Fault.Target].Snapshot()
		return t.Cleared && normal && (!t.hadWork || s.Driving || !hasReleasedWork(s))
	case FaultRobotBattery:
		return t.EffectObserved && normal
	case FaultAsrsNoRead:
		return t.Cleared
	}
	return t.Cleared && normal
}

// faultReading says, from this tick, whether the fault's effect is showing and
// whether the state it disturbs is back to normal.
func (e *Engine) faultReading(f Fault, events map[string][]asrs.Event) (shows, normal bool) {
	switch f.Kind {
	case FaultRobotBlocked:
		blocked := hasError(e.robots[f.Target].Snapshot(), robot.ErrRobotBlocked)
		return blocked, !blocked
	case FaultRobotDisconnect:
		d := e.disconnected[f.Target]
		return d, !d
	case FaultRobotBattery:
		low := e.robots[f.Target].Snapshot().StateOfCharge <= f.Value
		return low, !low
	case FaultAsrsUnit:
		held := false
		for _, u := range e.systems[f.Target].Snapshot().Units {
			if u.ID == fmt.Sprintf("A%d", f.Aisle) {
				held = u.State == asrs.UnitHeld
			}
		}
		return held, !held
	case FaultAsrsNoRead:
		for _, ev := range events[f.Target] {
			if ev.Kind == asrs.EventPortArrival && ev.PortID == f.Port && ev.ContainerID == "" {
				return true, false
			}
		}
	}
	return false, true
}

// resolved: nothing is left to wait for. A fault that was cleared must have
// recovered; one that was left on needs only its effect seen (or none to read).
func (r *scenarioRun) resolved() bool {
	for _, t := range r.tracks {
		if t.Recovered || (!t.Cleared && (!t.EffectRequired || t.EffectObserved)) {
			continue
		}
		return false
	}
	return true
}

// judge is the verdict, from the observations only.
func (r *scenarioRun) judge() *Verdict {
	var reasons []string
	for _, s := range r.steps {
		switch {
		case !s.Executed:
			reasons = append(reasons, fmt.Sprintf("step %d did not run", s.Step.Step))
		case s.Error != "":
			reasons = append(reasons, fmt.Sprintf("step %d (%s %s) failed: %s", s.Step.Step, s.Step.Op, describe(s.Step.Fault), s.Error))
		}
	}
	for _, t := range r.tracks {
		if t.EffectRequired && !t.EffectObserved {
			reasons = append(reasons, fmt.Sprintf("%s was injected at step %d but its effect was never seen in the emulator's state", describe(t.Fault), t.InjectedBy.Step))
		}
		if t.Cleared && !t.Recovered {
			reasons = append(reasons, fmt.Sprintf("%s did not recover within the run (%v s after the last step)", describe(t.Fault), r.sc.SettleSeconds))
		}
	}
	return &Verdict{Pass: len(reasons) == 0, Reasons: reasons}
}

func describe(f Fault) string {
	s := fmt.Sprintf("%s on %s", f.Kind, f.Target)
	switch f.Kind {
	case FaultAsrsUnit:
		s += fmt.Sprintf(" aisle %d", f.Aisle)
	case FaultAsrsNoRead:
		s += " port " + f.Port
	}
	return s
}
