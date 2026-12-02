package mcp

import (
	"fmt"
	"strings"
	"time"

	"github.com/IQVO/equipment-emulator/internal/application/engine"
)

// The wire shapes of the scenario tools and of the ground truth (ADR 0008).
// Every simulated time is RFC 3339 in UTC (the emulator's clock), every
// *SimSeconds is simulated seconds relative to the start of the run. A list is
// always present: [] and never null.

func simTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func optTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return simTime(t)
}

func optSeconds(ok bool, v float64) *float64 {
	if !ok {
		return nil
	}
	return &v
}

// stepFaultView is the fault of a step or a change: a clear carries no battery value.
func stepFaultView(op string, f engine.Fault) faultView {
	v := toFaultView(f)
	if op == engine.StepClearFault {
		v.Value = nil
	}
	return v
}

type scenarioStepView struct {
	Step         int       `json:"step"`
	AtSimSeconds float64   `json:"atSimSeconds"`
	Op           string    `json:"op"`
	Fault        faultView `json:"fault"`
}

type scenarioView struct {
	Name               string             `json:"name"`
	Description        string             `json:"description"`
	Seed               int64              `json:"seed"`
	DurationSimSeconds float64            `json:"durationSimSeconds"`
	SettleSimSeconds   float64            `json:"settleSimSeconds"`
	Steps              []scenarioStepView `json:"steps"`
}

type runSummaryView struct {
	RunID     string `json:"runId"`
	Scenario  string `json:"scenario"`
	Status    string `json:"status"`
	StartedAt string `json:"startedAt"`
}

type scenariosOutput struct {
	Items      []scenarioView   `json:"items"`
	RecentRuns []runSummaryView `json:"recentRuns"`
}

func toScenarioView(s engine.Scenario) scenarioView {
	v := scenarioView{Name: s.Name, Description: s.Description, Seed: s.Seed, DurationSimSeconds: s.DurationSeconds(),
		SettleSimSeconds: s.SettleSeconds, Steps: []scenarioStepView{}}
	for _, st := range s.Steps {
		v.Steps = append(v.Steps, scenarioStepView{Step: st.Step, AtSimSeconds: st.AtSeconds, Op: st.Op, Fault: stepFaultView(st.Op, st.Fault)})
	}
	return v
}

func toScenariosOutput(scs []engine.Scenario, runs []engine.RunSummary) scenariosOutput {
	out := scenariosOutput{Items: []scenarioView{}, RecentRuns: []runSummaryView{}}
	for _, s := range scs {
		out.Items = append(out.Items, toScenarioView(s))
	}
	for _, r := range runs {
		out.RecentRuns = append(out.RecentRuns, runSummaryView{RunID: r.ID, Scenario: r.Scenario, Status: string(r.Status), StartedAt: simTime(r.StartedAt)})
	}
	return out
}

type plannedStepView struct {
	Step         int       `json:"step"`
	AtSimSeconds float64   `json:"atSimSeconds"`
	At           string    `json:"at"`
	Op           string    `json:"op"`
	Fault        faultView `json:"fault"`
}

// runPlanView is what run_scenario answers, dry run or not: the same fields, so
// the proposal and the started run can be compared.
type runPlanView struct {
	DryRun             bool              `json:"dryRun"`
	Applied            bool              `json:"applied"`
	RunID              string            `json:"runId,omitempty"`
	Scenario           string            `json:"scenario"`
	Seed               int64             `json:"seed"`
	StartsAt           string            `json:"startsAt"`
	CanStart           bool              `json:"canStart"`
	ActiveRunID        string            `json:"activeRunId,omitempty"`
	DurationSimSeconds float64           `json:"durationSimSeconds"`
	SettleSimSeconds   float64           `json:"settleSimSeconds"`
	Timeline           []plannedStepView `json:"timeline"`
}

func toRunPlanView(p engine.RunPlan, dryRun bool) runPlanView {
	v := runPlanView{DryRun: dryRun, Applied: p.Applied, RunID: p.RunID, Scenario: p.Scenario.Name, Seed: p.Scenario.Seed,
		StartsAt: simTime(p.StartsAt), CanStart: p.CanStart, ActiveRunID: p.ActiveRunID,
		DurationSimSeconds: p.Scenario.DurationSeconds(), SettleSimSeconds: p.Scenario.SettleSeconds, Timeline: []plannedStepView{}}
	for _, st := range p.Timeline {
		v.Timeline = append(v.Timeline, plannedStepView{Step: st.Step.Step, AtSimSeconds: st.Step.AtSeconds, At: simTime(st.At),
			Op: st.Step.Op, Fault: stepFaultView(st.Step.Op, st.Step.Fault)})
	}
	return v
}

type sourceView struct {
	Kind     string `json:"kind"`
	Via      string `json:"via,omitempty"`
	Scenario string `json:"scenario,omitempty"`
	RunID    string `json:"runId,omitempty"`
	Step     int    `json:"step,omitempty"`
}

func toSourceView(s engine.Source) sourceView {
	return sourceView{Kind: s.Kind, Via: s.Via, Scenario: s.Scenario, RunID: s.RunID, Step: s.Step}
}

type stepResultView struct {
	Step                 int       `json:"step"`
	AtSimSeconds         float64   `json:"atSimSeconds"`
	Op                   string    `json:"op"`
	Fault                faultView `json:"fault"`
	Executed             bool      `json:"executed"`
	ExecutedAt           string    `json:"executedAt,omitempty"`
	ExecutedAtSimSeconds *float64  `json:"executedAtSimSeconds,omitempty"`
	Changed              bool      `json:"changed"`
	Error                string    `json:"error,omitempty"`
}

type orderView struct {
	At           string  `json:"at"`
	AtSimSeconds float64 `json:"atSimSeconds"`
	OrderID      string  `json:"orderId"`
	UpdateID     uint32  `json:"updateId"`
	Outcome      string  `json:"outcome"`
	Reason       string  `json:"reason,omitempty"`
}

type robotOrdersView struct {
	SerialNumber string      `json:"serialNumber"`
	Count        int         `json:"count"`
	Accepted     int         `json:"accepted"`
	Rejected     int         `json:"rejected"`
	Orders       []orderView `json:"orders"`
}

type transitionView struct {
	At           string  `json:"at"`
	AtSimSeconds float64 `json:"atSimSeconds"`
	Subject      string  `json:"subject"`
	ID           string  `json:"id"`
	From         string  `json:"from"`
	To           string  `json:"to"`
}

type faultOutcomeView struct {
	Fault                    faultView   `json:"fault"`
	InjectedBy               sourceView  `json:"injectedBy"`
	InjectedAt               string      `json:"injectedAt"`
	InjectedAtSimSeconds     float64     `json:"injectedAtSimSeconds"`
	EffectObservable         bool        `json:"effectObservable"`
	EffectObserved           bool        `json:"effectObserved"`
	EffectObservedAt         string      `json:"effectObservedAt,omitempty"`
	EffectObservedAtSimSecs  *float64    `json:"effectObservedAtSimSeconds,omitempty"`
	Cleared                  bool        `json:"cleared"`
	ClearedBy                *sourceView `json:"clearedBy,omitempty"`
	ClearedAt                string      `json:"clearedAt,omitempty"`
	ClearedAtSimSeconds      *float64    `json:"clearedAtSimSeconds,omitempty"`
	Recovered                bool        `json:"recovered"`
	RecoveredAt              string      `json:"recoveredAt,omitempty"`
	RecoveredAtSimSeconds    *float64    `json:"recoveredAtSimSeconds,omitempty"`
	TimeToRecoverySimSeconds *float64    `json:"timeToRecoverySimSeconds,omitempty"`
	RecoveryLagSimSeconds    *float64    `json:"recoveryLagSimSeconds,omitempty"`
}

type interventionView struct {
	At           string     `json:"at"`
	AtSimSeconds float64    `json:"atSimSeconds"`
	Op           string     `json:"op"`
	Fault        faultView  `json:"fault"`
	Source       sourceView `json:"source"`
}

type verdictView struct {
	Pass    bool     `json:"pass"`
	Reasons []string `json:"reasons"`
}

type runResultView struct {
	RunID             string             `json:"runId"`
	Scenario          string             `json:"scenario"`
	Seed              int64              `json:"seed"`
	Status            string             `json:"status"`
	StartedAt         string             `json:"startedAt"`
	FinishedAt        string             `json:"finishedAt,omitempty"`
	ElapsedSimSeconds float64            `json:"elapsedSimSeconds"`
	Steps             []stepResultView   `json:"steps"`
	OrdersReceived    []robotOrdersView  `json:"ordersReceived"`
	StateTransitions  []transitionView   `json:"stateTransitions"`
	Faults            []faultOutcomeView `json:"faults"`
	Interventions     []interventionView `json:"interventions"`
	Verdict           *verdictView       `json:"verdict,omitempty"`
	Truncated         bool               `json:"truncated"`
}

func toRunResultView(r engine.RunResult) runResultView {
	v := runResultView{RunID: r.ID, Scenario: r.Scenario.Name, Seed: r.Scenario.Seed, Status: string(r.Status), StartedAt: simTime(r.StartedAt),
		FinishedAt: optTime(r.FinishedAt), ElapsedSimSeconds: r.ElapsedSeconds, Truncated: r.Truncated,
		Steps: []stepResultView{}, OrdersReceived: []robotOrdersView{}, StateTransitions: []transitionView{},
		Faults: []faultOutcomeView{}, Interventions: []interventionView{}}
	for _, s := range r.Steps {
		sv := stepResultView{Step: s.Step.Step, AtSimSeconds: s.Step.AtSeconds, Op: s.Step.Op, Fault: stepFaultView(s.Step.Op, s.Step.Fault),
			Executed: s.Executed, Changed: s.Changed, Error: s.Error}
		if s.Executed {
			sv.ExecutedAt, sv.ExecutedAtSimSeconds = simTime(s.ExecutedAt), optSeconds(true, s.ExecutedAtSeconds)
		}
		v.Steps = append(v.Steps, sv)
	}
	for _, ro := range r.Orders {
		v.OrdersReceived = append(v.OrdersReceived, toRobotOrdersView(ro))
	}
	for _, t := range r.Transitions {
		v.StateTransitions = append(v.StateTransitions, transitionView{At: simTime(t.At), AtSimSeconds: t.AtSeconds, Subject: t.Subject, ID: t.ID, From: t.From, To: t.To})
	}
	for _, f := range r.Faults {
		v.Faults = append(v.Faults, toFaultOutcomeView(f))
	}
	for _, i := range r.Interventions {
		v.Interventions = append(v.Interventions, interventionView{At: simTime(i.At), AtSimSeconds: i.AtSeconds, Op: i.Op,
			Fault: stepFaultView(i.Op, i.Fault), Source: toSourceView(i.Source)})
	}
	if r.Verdict != nil {
		v.Verdict = &verdictView{Pass: r.Verdict.Pass, Reasons: append([]string{}, r.Verdict.Reasons...)}
	}
	return v
}

func toRobotOrdersView(ro engine.RobotOrders) robotOrdersView {
	v := robotOrdersView{SerialNumber: ro.Serial, Count: len(ro.Orders), Orders: []orderView{}}
	for _, o := range ro.Orders {
		if o.Outcome == engine.OrderAccepted {
			v.Accepted++
		} else {
			v.Rejected++
		}
		v.Orders = append(v.Orders, orderView{At: simTime(o.At), AtSimSeconds: o.AtSeconds, OrderID: o.OrderID, UpdateID: o.UpdateID, Outcome: o.Outcome, Reason: o.Reason})
	}
	return v
}

func toFaultOutcomeView(f engine.FaultOutcome) faultOutcomeView {
	v := faultOutcomeView{Fault: toFaultView(f.Fault), InjectedBy: toSourceView(f.InjectedBy), InjectedAt: simTime(f.InjectedAt),
		InjectedAtSimSeconds: f.InjectedAtSeconds, EffectObservable: f.EffectRequired, EffectObserved: f.EffectObserved,
		Cleared: f.Cleared, Recovered: f.Recovered}
	if f.EffectObserved {
		v.EffectObservedAt, v.EffectObservedAtSimSecs = simTime(f.EffectObservedAt), optSeconds(true, f.EffectObservedAtSeconds)
	}
	if f.Cleared {
		by := toSourceView(f.ClearedBy)
		v.ClearedBy, v.ClearedAt, v.ClearedAtSimSeconds = &by, simTime(f.ClearedAt), optSeconds(true, f.ClearedAtSeconds)
	}
	if f.Recovered {
		v.RecoveredAt, v.RecoveredAtSimSeconds = simTime(f.RecoveredAt), optSeconds(true, f.RecoveredAtSeconds)
		v.TimeToRecoverySimSeconds = optSeconds(true, f.TimeToRecoverySeconds)
		v.RecoveryLagSimSeconds = optSeconds(f.Cleared, f.RecoveryLagSeconds)
	}
	return v
}

// --- ground truth --------------------------------------------------------------

// causeView is the ground truth of one fault: what was injected, when, by what,
// and which fields of the read model it explains.
type causeView struct {
	Fault      faultView   `json:"fault"`
	Active     bool        `json:"active"`
	InjectedAt string      `json:"injectedAt"`
	Source     sourceView  `json:"source"`
	ClearedAt  string      `json:"clearedAt,omitempty"`
	ClearedBy  *sourceView `json:"clearedBy,omitempty"`
	Explains   []string    `json:"explains"`
}

func toCauseViews(cs []engine.Cause) []causeView {
	out := []causeView{}
	for _, c := range cs {
		v := causeView{Fault: toFaultView(c.Fault), Active: c.Active, InjectedAt: simTime(c.InjectedAt), Source: toSourceView(c.Source), Explains: explains(c.Fault)}
		if !c.Active {
			by := toSourceView(c.ClearedBy)
			v.ClearedAt, v.ClearedBy = simTime(c.ClearedAt), &by
		}
		out = append(out, v)
	}
	return out
}

// explains names the fields of the get_robot / get_asrs read model that a
// fault of this kind accounts for. One table, so a diagnosis can be scored
// against what the emulator knows.
func explains(f engine.Fault) []string {
	switch f.Kind {
	case engine.FaultRobotBlocked:
		return []string{"errors[ROBOT_BLOCKED]", "driving"}
	case engine.FaultRobotBattery:
		if f.Value <= 0 {
			return []string{"stateOfCharge", "errors[BATTERY_EMPTY]"}
		}
		return []string{"stateOfCharge"}
	case engine.FaultRobotDisconnect:
		return []string{"connected"}
	case engine.FaultAsrsUnit:
		return []string{fmt.Sprintf("units[A%d].state", f.Aisle)}
	case engine.FaultAsrsNoRead:
		return []string{fmt.Sprintf("PORT_ARRIVAL telegrams of port %s carry no containerId", f.Port)}
	}
	return []string{}
}

type explainRobotOutput struct {
	SerialNumber string      `json:"serialNumber"`
	Injected     bool        `json:"injected"`
	Causes       []causeView `json:"causes"`
	Summary      string      `json:"summary"`
}

func toExplainRobotOutput(serial string, cs []engine.Cause) explainRobotOutput {
	out := explainRobotOutput{SerialNumber: serial, Causes: toCauseViews(cs), Summary: summarize(serial, cs)}
	for _, c := range cs {
		out.Injected = out.Injected || c.Active
	}
	return out
}

func describeSource(s engine.Source) string {
	if s.Kind == engine.SourceScenario {
		return fmt.Sprintf("scenario %s step %d (%s)", s.Scenario, s.Step, s.RunID)
	}
	return "a manual change via " + s.Via
}

// summarize says in one sentence what ground truth knows about the target now.
func summarize(serial string, cs []engine.Cause) string {
	var active []string
	for _, c := range cs {
		if c.Active {
			active = append(active, fmt.Sprintf("%s injected at %s by %s", c.Fault.Kind, simTime(c.InjectedAt), describeSource(c.Source)))
		}
	}
	switch {
	case len(active) > 0:
		return serial + ": " + strings.Join(active, "; ")
	case len(cs) > 0:
		c := cs[0]
		return fmt.Sprintf("no injected fault acts on %s now; the last was %s, injected at %s by %s and cleared at %s by %s",
			serial, c.Fault.Kind, simTime(c.InjectedAt), describeSource(c.Source), simTime(c.ClearedAt), describeSource(c.ClearedBy))
	}
	return "no injected fault has acted on " + serial + " since the world was last reset: its state is its own"
}
