package engine

import (
	"errors"
	"time"
)

// The vocabulary of a scenario run and its result (ADR 0008): the errors, the
// bounds, the statuses and the shapes the engine answers with.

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
