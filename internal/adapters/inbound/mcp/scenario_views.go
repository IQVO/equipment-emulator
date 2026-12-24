package mcp

import (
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
