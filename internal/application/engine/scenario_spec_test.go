package engine

import (
	"strings"
	"testing"
	"time"
)

var testStart = time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)

func f64(v float64) *float64 { return &v }

// worldWith is the test world with the given scenarios; its robot is R1 and
// its AS/RS is ASRS1 (one aisle, an INPUT port IN1 and an OUTPUT port OUT1).
func worldWith(sc ...ScenarioSpec) World {
	w := world()
	w.Scenarios = sc
	return w
}

func blockAndClear() ScenarioSpec {
	return ScenarioSpec{Name: "block-and-clear", Description: "R1 is blocked for 20 s", Seed: 7, Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(5), Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
		{AtSimSeconds: f64(25), Kind: "clear_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
	}}
}

func TestScenariosCompileFromTheWorldFile(t *testing.T) {
	got, err := worldWith(blockAndClear()).CompileScenarios()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("scenarios = %+v", got)
	}
	s := got[0]
	if s.Name != "block-and-clear" || s.Seed != 7 || s.SettleSeconds != DefaultSettleSeconds || len(s.Steps) != 2 || s.DurationSeconds() != 25 {
		t.Fatalf("scenario = %+v", s)
	}
	if st := s.Steps[0]; st.Step != 1 || st.AtSeconds != 5 || st.Op != StepInjectFault ||
		st.Fault != (Fault{Kind: FaultRobotBlocked, Target: "R1", Active: true}) {
		t.Fatalf("step 1 = %+v", st)
	}
	if st := s.Steps[1]; st.Step != 2 || st.Op != StepClearFault || st.Fault.Active {
		t.Fatalf("step 2 = %+v", st)
	}
}

func TestAWorldWithoutScenariosHasNone(t *testing.T) {
	got, err := world().CompileScenarios()
	if err != nil || len(got) != 0 {
		t.Fatalf("scenarios = %+v, %v", got, err)
	}
}

// Every refusal names the scenario and the step, so a bad world file is fixed from the log line.
func TestScenarioValidationRefusesWhatTheWorldCannotRun(t *testing.T) {
	step := func(at float64, kind, fk, target string) ScenarioStepSpec {
		return ScenarioStepSpec{AtSimSeconds: f64(at), Kind: kind, FaultKind: fk, Target: target}
	}
	one := func(name string, steps ...ScenarioStepSpec) ScenarioSpec {
		return ScenarioSpec{Name: name, Steps: steps}
	}
	for name, tc := range map[string]struct {
		sc   []ScenarioSpec
		want string
	}{
		"empty name":                            {[]ScenarioSpec{one("", step(0, "inject_fault", "ROBOT_BLOCKED", "R1"))}, "name"},
		"name that is not a slug":               {[]ScenarioSpec{one("Block R1", step(0, "inject_fault", "ROBOT_BLOCKED", "R1"))}, "name"},
		"duplicate name":                        {[]ScenarioSpec{blockAndClear(), blockAndClear()}, "duplicate"},
		"no steps":                              {[]ScenarioSpec{one("empty")}, "at least one step"},
		"unknown step kind":                     {[]ScenarioSpec{one("x", step(0, "break_fault", "ROBOT_BLOCKED", "R1"))}, `step 1: kind "break_fault"`},
		"unknown fault kind":                    {[]ScenarioSpec{one("x", step(0, "inject_fault", "ROBOT_EXPLODES", "R1"))}, `step 1: faultKind "ROBOT_EXPLODES"`},
		"missing fault kind":                    {[]ScenarioSpec{one("x", step(0, "inject_fault", "", "R1"))}, "faultKind"},
		"unknown robot":                         {[]ScenarioSpec{one("x", step(0, "inject_fault", "ROBOT_BLOCKED", "R9"))}, `target "R9"`},
		"unknown asrs":                          {[]ScenarioSpec{one("x", step(0, "inject_fault", "ASRS_UNIT", "NOPE"))}, `target "NOPE"`},
		"a robot kind on an asrs":               {[]ScenarioSpec{one("x", step(0, "inject_fault", "ROBOT_BLOCKED", "ASRS1"))}, `target "ASRS1"`},
		"a field violation on an asrs":          {[]ScenarioSpec{one("x", step(0, "inject_fault", "ROBOT_FIELD_VIOLATION", "ASRS1"))}, `target "ASRS1"`},
		"a field violation on an unknown robot": {[]ScenarioSpec{one("x", step(0, "inject_fault", "ROBOT_FIELD_VIOLATION", "R9"))}, `target "R9"`},
		"a value on a field violation":          {[]ScenarioSpec{one("x", ScenarioStepSpec{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "ROBOT_FIELD_VIOLATION", Target: "R1", Value: f64(5)})}, "value"},
		"missing time":                          {[]ScenarioSpec{one("x", ScenarioStepSpec{Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"})}, "atSimSeconds"},
		"negative time":                         {[]ScenarioSpec{one("x", step(-1, "inject_fault", "ROBOT_BLOCKED", "R1"))}, "atSimSeconds"},
		"beyond a simulated day":                {[]ScenarioSpec{one("x", step(86401, "inject_fault", "ROBOT_BLOCKED", "R1"))}, "atSimSeconds"},
		"steps out of order":                    {[]ScenarioSpec{one("x", step(10, "inject_fault", "ROBOT_BLOCKED", "R1"), step(5, "clear_fault", "ROBOT_BLOCKED", "R1"))}, "step 2"},
		"aisle missing":                         {[]ScenarioSpec{one("x", step(0, "inject_fault", "ASRS_UNIT", "ASRS1"))}, "aisle"},
		"aisle outside":                         {[]ScenarioSpec{one("x", ScenarioStepSpec{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "ASRS_UNIT", Target: "ASRS1", Aisle: 9})}, "aisle"},
		"no-read without port":                  {[]ScenarioSpec{one("x", step(0, "inject_fault", "ASRS_NO_READ", "ASRS1"))}, "port"},
		"no-read on an input port":              {[]ScenarioSpec{one("x", ScenarioStepSpec{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "ASRS_NO_READ", Target: "ASRS1", Port: "IN1"})}, "OUTPUT"},
		"no-read on unknown port":               {[]ScenarioSpec{one("x", ScenarioStepSpec{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "ASRS_NO_READ", Target: "ASRS1", Port: "NOPE"})}, "port"},
		"battery without value":                 {[]ScenarioSpec{one("x", step(0, "inject_fault", "ROBOT_BATTERY", "R1"))}, "value"},
		"battery above 100":                     {[]ScenarioSpec{one("x", ScenarioStepSpec{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "ROBOT_BATTERY", Target: "R1", Value: f64(101)})}, "value"},
		"value on a clear":                      {[]ScenarioSpec{one("x", ScenarioStepSpec{AtSimSeconds: f64(0), Kind: "clear_fault", FaultKind: "ROBOT_BATTERY", Target: "R1", Value: f64(5)})}, "value"},
		"a parameter the kind does not use":     {[]ScenarioSpec{one("x", ScenarioStepSpec{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1", Aisle: 1})}, "aisle"},
		"settle beyond an hour":                 {[]ScenarioSpec{{Name: "x", SettleSeconds: f64(3601), Steps: []ScenarioStepSpec{step(0, "inject_fault", "ROBOT_BLOCKED", "R1")}}}, "settleSeconds"},
		"too many steps": {[]ScenarioSpec{one("x", func() []ScenarioStepSpec {
			var s []ScenarioStepSpec
			for range MaxScenarioSteps + 1 {
				s = append(s, step(0, "inject_fault", "ROBOT_BLOCKED", "R1"))
			}
			return s
		}()...)}, "steps"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := worldWith(tc.sc...).CompileScenarios()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want one mentioning %q", err, tc.want)
			}
		})
	}
}

func TestScenarioValidationAcceptsEveryFaultKind(t *testing.T) {
	sc := ScenarioSpec{Name: "all-kinds", Steps: []ScenarioStepSpec{
		{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
		{AtSimSeconds: f64(1), Kind: "inject_fault", FaultKind: "ROBOT_BATTERY", Target: "R1", Value: f64(0)},
		{AtSimSeconds: f64(2), Kind: "inject_fault", FaultKind: "ROBOT_DISCONNECT", Target: "R1"},
		{AtSimSeconds: f64(3), Kind: "inject_fault", FaultKind: "ASRS_UNIT", Target: "ASRS1", Aisle: 1},
		{AtSimSeconds: f64(3), Kind: "inject_fault", FaultKind: "ASRS_NO_READ", Target: "ASRS1", Port: "OUT1"},
		{AtSimSeconds: f64(4), Kind: "inject_fault", FaultKind: "ROBOT_FIELD_VIOLATION", Target: "R1"},
		{AtSimSeconds: f64(5), Kind: "clear_fault", FaultKind: "ROBOT_FIELD_VIOLATION", Target: "R1"},
	}}
	got, err := worldWith(sc).CompileScenarios()
	if err != nil {
		t.Fatal(err)
	}
	if bat := got[0].Steps[1].Fault; bat.Value != 0 || bat.Kind != FaultRobotBattery {
		t.Fatalf("battery step = %+v", bat)
	}
	if fv := got[0].Steps[5].Fault; fv != (Fault{Kind: FaultRobotFieldViolation, Target: "R1", Active: true}) {
		t.Fatalf("field violation step = %+v", fv)
	}
	if fv := got[0].Steps[6].Fault; fv.Active || fv.Kind != FaultRobotFieldViolation {
		t.Fatalf("field violation clear step = %+v", fv)
	}
}

// The refusal lists every kind the world file may name, so the log line is the whole answer.
func TestAnUnknownFaultKindIsRefusedWithEveryKindNamed(t *testing.T) {
	bad := worldWith(ScenarioSpec{Name: "x", Steps: []ScenarioStepSpec{{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "ROBOT_FIELD_VIOLATON", Target: "R1"}}})
	_, err := bad.CompileScenarios()
	if err == nil {
		t.Fatal("a misspelt fault kind compiled")
	}
	for _, kind := range []string{"ROBOT_BLOCKED", "ROBOT_BATTERY", "ROBOT_DISCONNECT", "ROBOT_FIELD_VIOLATION", "ASRS_UNIT", "ASRS_NO_READ"} {
		if !strings.Contains(err.Error(), kind) {
			t.Errorf("the refusal does not name %s: %v", kind, err)
		}
	}
}

// Build refuses a bad scenario too, so a process cannot boot (or reset) on one.
func TestBuildRefusesAWorldWithABadScenario(t *testing.T) {
	bad := worldWith(ScenarioSpec{Name: "x", Steps: []ScenarioStepSpec{{AtSimSeconds: f64(0), Kind: "inject_fault", FaultKind: "NOPE", Target: "R1"}}})
	if _, _, _, _, err := bad.Build(testStart); err == nil {
		t.Fatal("Build accepted a scenario with an unknown fault kind")
	}
}
