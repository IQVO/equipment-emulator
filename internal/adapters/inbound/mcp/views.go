package mcp

import (
	"time"

	"github.com/IQVO/equipment-emulator/internal/application/engine"
	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// The wire shapes of the tools (camelCase like the admin REST contract). Slices
// and maps are always present: an empty one is [] or {}, never null.

type robotErrorView struct {
	Type        string `json:"type"`
	Level       string `json:"level"`
	Description string `json:"description,omitempty"`
}

type faultView struct {
	Kind   string   `json:"kind"`
	Target string   `json:"target"`
	Aisle  int      `json:"aisle,omitempty"`
	Port   string   `json:"port,omitempty"`
	Value  *float64 `json:"value,omitempty"`
}

type robotView struct {
	SerialNumber  string  `json:"serialNumber"`
	Manufacturer  string  `json:"manufacturer"`
	Connected     bool    `json:"connected"`
	OrderID       string  `json:"orderId"`
	LastNodeID    string  `json:"lastNodeId"`
	X             float64 `json:"x"`
	Y             float64 `json:"y"`
	MapID         string  `json:"mapId"`
	Driving       bool    `json:"driving"`
	StateOfCharge float64 `json:"stateOfCharge"`
	Charging      bool    `json:"charging"`
	LoadID        string  `json:"loadId,omitempty"`
	// FieldViolation is VDA 5050 safetyState.fieldViolation: true while a ROBOT_FIELD_VIOLATION fault
	// holds the robot. It is never an errors[] entry (ADR 0009).
	FieldViolation bool             `json:"fieldViolation"`
	Errors         []robotErrorView `json:"errors"`
	Faults         []faultView      `json:"faults"`
}

type unitView struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	CurrentJob string `json:"currentJob"`
	Queued     int    `json:"queued"`
}

type asrsView struct {
	ID     string            `json:"id"`
	Slots  map[string]string `json:"slots"`
	Ports  map[string]string `json:"ports"`
	Units  []unitView        `json:"units"`
	Faults []faultView       `json:"faults"`
	// Causes is the ground truth of the faults injected on this AS/RS (ADR 0008).
	Causes []causeView `json:"causes"`
}

type clockView struct {
	SimulatedTime string  `json:"simulatedTime"`
	Speed         float64 `json:"speed"`
}

// faultChangeView is what inject_fault and clear_fault answer, dry run or not.
type faultChangeView struct {
	DryRun  bool      `json:"dryRun"`
	Applied bool      `json:"applied"`
	Changed bool      `json:"changed"`
	Op      string    `json:"op"`
	Fault   faultView `json:"fault"`
	Before  string    `json:"before"`
	After   string    `json:"after"`
	Effects []string  `json:"effects"`
}

type resetView struct {
	DryRun              bool        `json:"dryRun"`
	Applied             bool        `json:"applied"`
	Robots              int         `json:"robots"`
	Asrs                int         `json:"asrs"`
	FaultsCleared       []faultView `json:"faultsCleared"`
	ContainersDiscarded int         `json:"containersDiscarded"`
	JobsDiscarded       int         `json:"jobsDiscarded"`
	// ScenarioRunsDiscarded is the scenario runs (and results) in the history that the reset drops;
	// ScenarioRunAborted names the run in progress that it ends (ADR 0008).
	ScenarioRunsDiscarded int    `json:"scenarioRunsDiscarded"`
	ScenarioRunAborted    string `json:"scenarioRunAborted,omitempty"`
	ClockReset            bool   `json:"clockReset"`
}

func toFaultView(f engine.Fault) faultView {
	v := faultView{Kind: string(f.Kind), Target: f.Target, Aisle: f.Aisle, Port: f.Port}
	if f.Kind == engine.FaultRobotBattery {
		value := f.Value
		v.Value = &value
	}
	return v
}

func toFaultViews(fs []engine.Fault, keep func(engine.Fault) bool) []faultView {
	out := []faultView{}
	for _, f := range fs {
		if keep(f) {
			out = append(out, toFaultView(f))
		}
	}
	return out
}

func toRobotView(s robot.State, connected bool, faults []engine.Fault) robotView {
	v := robotView{
		SerialNumber: s.SerialNumber, Manufacturer: s.Manufacturer, Connected: connected,
		OrderID: s.OrderID, LastNodeID: s.LastNodeID, X: s.Position.X, Y: s.Position.Y, MapID: s.Position.MapID,
		Driving: s.Driving, StateOfCharge: s.StateOfCharge, Charging: s.Charging, LoadID: s.LoadID,
		FieldViolation: s.FieldViolation,
		Errors:         []robotErrorView{},
		Faults:         toFaultViews(faults, func(f engine.Fault) bool { return f.Target == s.SerialNumber && isRobotFault(f.Kind) }),
	}
	for _, e := range s.Errors {
		v.Errors = append(v.Errors, robotErrorView{Type: e.Type, Level: string(e.Level), Description: e.Description})
	}
	return v
}

func isRobotFault(k engine.FaultKind) bool {
	return k == engine.FaultRobotBlocked || k == engine.FaultRobotBattery || k == engine.FaultRobotDisconnect || k == engine.FaultRobotFieldViolation
}

func toAsrsView(v asrs.View, faults []engine.Fault, causes []engine.Cause) asrsView {
	out := asrsView{ID: v.ID, Slots: map[string]string{}, Ports: map[string]string{}, Units: []unitView{}, Causes: toCauseViews(causes),
		Faults: toFaultViews(faults, func(f engine.Fault) bool { return f.Target == v.ID && !isRobotFault(f.Kind) })}
	for k, c := range v.Slots {
		out.Slots[k] = c
	}
	for k, c := range v.Ports {
		out.Ports[k] = c
	}
	for _, u := range v.Units {
		out.Units = append(out.Units, unitView{ID: u.ID, State: string(u.State), CurrentJob: u.CurrentJob, Queued: u.Queued})
	}
	return out
}

func toClockView(c engine.ClockView) clockView {
	return clockView{SimulatedTime: c.Now.UTC().Format(time.RFC3339Nano), Speed: c.Speed}
}

func toFaultChangeView(c engine.FaultChange, dryRun bool) faultChangeView {
	effects := c.Effects
	if effects == nil {
		effects = []string{}
	}
	return faultChangeView{DryRun: dryRun, Applied: c.Applied, Changed: c.Changed, Op: c.Op, Fault: toFaultView(c.Fault),
		Before: c.Before, After: c.After, Effects: effects}
}

func toResetView(p engine.ResetPlan, dryRun bool) resetView {
	return resetView{DryRun: dryRun, Applied: p.Applied, Robots: p.Robots, Asrs: p.Asrs,
		FaultsCleared:       toFaultViews(p.FaultsCleared, func(engine.Fault) bool { return true }),
		ContainersDiscarded: p.ContainersDiscarded, JobsDiscarded: p.JobsDiscarded,
		ScenarioRunsDiscarded: p.RunsDiscarded, ScenarioRunAborted: p.RunAborted}
}
