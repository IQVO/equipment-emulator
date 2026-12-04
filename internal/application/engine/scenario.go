package engine

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"
)

// Named fault scenarios (ADR 0008). A scenario is a named, seeded fault
// timeline declared in the world file: the steps inject or clear faults at
// simulated times. A run is driven by the simulated clock only (scenario_run.go),
// so the same scenario with the same tick gives the same result.

// The two things a step does.
const (
	StepInjectFault = "inject_fault"
	StepClearFault  = "clear_fault"
)

// Bounds that keep a world file and a run finite.
const (
	// DefaultSettleSeconds is how long a run keeps observing after its last step
	// when a fault has not yet been seen to take effect or recover.
	DefaultSettleSeconds = 30.0
	MaxSettleSeconds     = 3600.0
	MaxScenarios         = 50
	MaxScenarioSteps     = 100
	// MaxScenarioSeconds is the latest a step may fire: one simulated day.
	MaxScenarioSeconds = 86400.0
)

var scenarioName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)

// ScenarioSpec is one scenario as the world file declares it.
type ScenarioSpec struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Seed        int64  `yaml:"seed"`
	// SettleSeconds: how long after the last step the run keeps watching for
	// the effect and the recovery of its faults. Omitted: DefaultSettleSeconds.
	SettleSeconds *float64           `yaml:"settleSeconds"`
	Steps         []ScenarioStepSpec `yaml:"steps"`
}

// ScenarioStepSpec is one step. AtSimSeconds is relative to the start of the
// run; Value is a pointer so that a missing value is told from 0.
type ScenarioStepSpec struct {
	AtSimSeconds *float64 `yaml:"atSimSeconds"`
	Kind         string   `yaml:"kind"` // inject_fault | clear_fault
	FaultKind    string   `yaml:"faultKind"`
	Target       string   `yaml:"target"`
	Aisle        int      `yaml:"aisle"`
	Port         string   `yaml:"port"`
	Value        *float64 `yaml:"value"`
}

// Scenario is a validated scenario.
type Scenario struct {
	Name          string
	Description   string
	Seed          int64
	SettleSeconds float64
	Steps         []ScenarioStep
}

// ScenarioStep is one validated step; Step is its 1-based number.
type ScenarioStep struct {
	Step      int
	AtSeconds float64
	Op        string // StepInjectFault or StepClearFault
	Fault     Fault  // normalised; Active for an inject
}

// DurationSeconds is the time of the last step.
func (s Scenario) DurationSeconds() float64 {
	if len(s.Steps) == 0 {
		return 0
	}
	return s.Steps[len(s.Steps)-1].AtSeconds
}

// at is the step's time as a duration (steps fire on the first tick at or after it).
func (st ScenarioStep) at() time.Duration { return secs(st.AtSeconds) }

// CompileScenarios validates the scenarios of the world file against the world and
// returns them in file order. It refuses an unknown step kind, fault kind or
// target, a parameter the fault kind does not take, and a timeline that is not
// in time order. An error names the scenario and the step.
func (w World) CompileScenarios() ([]Scenario, error) {
	if len(w.Scenarios) > MaxScenarios {
		return nil, fmt.Errorf("scenarios: %d declared, at most %d are allowed", len(w.Scenarios), MaxScenarios)
	}
	var out []Scenario
	var errs []error
	seen := map[string]bool{}
	for i, spec := range w.Scenarios {
		sc, err := w.compileScenario(i, spec)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if seen[sc.Name] {
			errs = append(errs, fmt.Errorf("scenario %q is declared twice (duplicate name)", sc.Name))
			continue
		}
		seen[sc.Name] = true
		out = append(out, sc)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return out, nil
}

func (w World) compileScenario(index int, spec ScenarioSpec) (Scenario, error) {
	label := fmt.Sprintf("scenario %q", spec.Name)
	if !scenarioName.MatchString(spec.Name) {
		return Scenario{}, fmt.Errorf("scenario #%d: name %q must be 1-64 lowercase letters, digits and hyphens, starting and ending with a letter or digit", index+1, spec.Name)
	}
	sc := Scenario{Name: spec.Name, Description: spec.Description, Seed: spec.Seed, SettleSeconds: DefaultSettleSeconds}
	if spec.SettleSeconds != nil {
		if v := *spec.SettleSeconds; math.IsNaN(v) || v < 0 || v > MaxSettleSeconds {
			return Scenario{}, fmt.Errorf("%s: settleSeconds %v must be between 0 and %v", label, v, MaxSettleSeconds)
		}
		sc.SettleSeconds = *spec.SettleSeconds
	}
	if len(spec.Steps) == 0 {
		return Scenario{}, fmt.Errorf("%s: needs at least one step", label)
	}
	if len(spec.Steps) > MaxScenarioSteps {
		return Scenario{}, fmt.Errorf("%s: %d steps, at most %d are allowed", label, len(spec.Steps), MaxScenarioSteps)
	}
	var errs []error
	last := 0.0
	for i, s := range spec.Steps {
		st, err := w.compileStep(i+1, s, last)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s step %d: %w", label, i+1, err))
			continue
		}
		last = st.AtSeconds
		sc.Steps = append(sc.Steps, st)
	}
	if err := errors.Join(errs...); err != nil {
		return Scenario{}, err
	}
	return sc, nil
}

func (w World) compileStep(n int, s ScenarioStepSpec, last float64) (ScenarioStep, error) {
	if s.AtSimSeconds == nil {
		return ScenarioStep{}, errors.New("atSimSeconds is required")
	}
	at := *s.AtSimSeconds
	if math.IsNaN(at) || at < 0 || at > MaxScenarioSeconds {
		return ScenarioStep{}, fmt.Errorf("atSimSeconds %v must be between 0 and %v", at, MaxScenarioSeconds)
	}
	if at < last {
		return ScenarioStep{}, fmt.Errorf("atSimSeconds %v is before the previous step (%v): steps are in time order", at, last)
	}
	if s.Kind != StepInjectFault && s.Kind != StepClearFault {
		return ScenarioStep{}, fmt.Errorf("kind %q is not %s or %s", s.Kind, StepInjectFault, StepClearFault)
	}
	f := Fault{Kind: FaultKind(s.FaultKind), Target: s.Target, Active: s.Kind == StepInjectFault}
	if err := w.checkStepFault(s, f); err != nil {
		return ScenarioStep{}, err
	}
	f.Aisle, f.Port = s.Aisle, s.Port
	if s.Value != nil {
		f.Value = *s.Value
	}
	return ScenarioStep{Step: n, AtSeconds: at, Op: s.Kind, Fault: normalize(f)}, nil
}

// checkStepFault refuses a fault kind or target the world does not have and
// every parameter the kind does not take.
func (w World) checkStepFault(s ScenarioStepSpec, f Fault) error {
	switch f.Kind {
	case FaultRobotBlocked, FaultRobotDisconnect, FaultRobotBattery, FaultRobotFieldViolation:
		if !w.hasRobot(s.Target) {
			return fmt.Errorf("target %q is not a robot of the world (faultKind %s)", s.Target, f.Kind)
		}
	case FaultAsrsUnit, FaultAsrsNoRead:
		if _, ok := w.asrsSpec(s.Target); !ok {
			return fmt.Errorf("target %q is not an AS/RS of the world (faultKind %s)", s.Target, f.Kind)
		}
	default:
		return fmt.Errorf("faultKind %q is not one of ROBOT_BLOCKED, ROBOT_BATTERY, ROBOT_DISCONNECT, ROBOT_FIELD_VIOLATION, ASRS_UNIT, ASRS_NO_READ", s.FaultKind)
	}
	return w.checkStepParams(s, f)
}

func (w World) checkStepParams(s ScenarioStepSpec, f Fault) error {
	spec, _ := w.asrsSpec(s.Target)
	for _, check := range []func() error{
		func() error { return checkAisleParam(s, f, spec) },
		func() error { return checkPortParam(s, f, spec) },
		func() error { return checkValueParam(s, f) },
	} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

// checkAisleParam: aisle is the parameter of ASRS_UNIT, in the AS/RS's aisles, and of nothing else.
func checkAisleParam(s ScenarioStepSpec, f Fault, spec AsrsSpec) error {
	switch {
	case f.Kind != FaultAsrsUnit && s.Aisle != 0:
		return fmt.Errorf("aisle is not a parameter of %s", f.Kind)
	case f.Kind == FaultAsrsUnit && (s.Aisle < 1 || s.Aisle > spec.Aisles):
		return fmt.Errorf("aisle %d must be between 1 and %d (the aisles of %s)", s.Aisle, spec.Aisles, s.Target)
	}
	return nil
}

// checkPortParam: port is the parameter of ASRS_NO_READ, an OUTPUT port of the AS/RS, and of nothing else.
func checkPortParam(s ScenarioStepSpec, f Fault, spec AsrsSpec) error {
	switch {
	case f.Kind != FaultAsrsNoRead && s.Port != "":
		return fmt.Errorf("port is not a parameter of %s", f.Kind)
	case f.Kind == FaultAsrsNoRead && !spec.hasPort(s.Port, "OUTPUT"):
		return fmt.Errorf("port %q must be an OUTPUT port of %s", s.Port, s.Target)
	}
	return nil
}

// checkValueParam: value (the state of charge) is the parameter of injecting ROBOT_BATTERY, and of nothing else.
func checkValueParam(s ScenarioStepSpec, f Fault) error {
	wantValue := f.Kind == FaultRobotBattery && f.Active
	switch {
	case !wantValue && s.Value != nil:
		return fmt.Errorf("value is not a parameter of %s on a %s step", f.Kind, s.Kind)
	case wantValue && (s.Value == nil || math.IsNaN(*s.Value) || *s.Value < 0 || *s.Value > 100):
		return errors.New("value (the state of charge, 0 to 100) is required to inject ROBOT_BATTERY")
	}
	return nil
}

func (w World) hasRobot(serial string) bool {
	for _, r := range w.Robots {
		if r.SerialNumber == serial {
			return true
		}
	}
	return false
}

func (w World) asrsSpec(id string) (AsrsSpec, bool) {
	for _, a := range w.Asrs {
		if a.ID == id {
			return a, true
		}
	}
	return AsrsSpec{}, false
}

func (a AsrsSpec) hasPort(id, kind string) bool {
	for _, p := range a.Ports {
		if p.ID == id && p.Kind == kind {
			return true
		}
	}
	return false
}
