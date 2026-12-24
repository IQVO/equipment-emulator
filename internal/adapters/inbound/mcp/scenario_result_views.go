package mcp

import "github.com/IQVO/equipment-emulator/internal/application/engine"

// The wire shape of get_scenario_result (ADR 0008): everything the emulator
// observed in one run. Simulated times are RFC 3339 UTC, *SimSeconds are
// relative to the start of the run, lists are [] and never null, and a time or
// a duration that has not happened yet is left out.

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
