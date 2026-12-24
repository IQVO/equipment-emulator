package mcp

import (
	"fmt"
	"strings"

	"github.com/IQVO/equipment-emulator/internal/application/engine"
)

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
	case engine.FaultRobotFieldViolation:
		return []string{"fieldViolation", "driving"} // no errors[] entry by design (ADR 0009)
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
