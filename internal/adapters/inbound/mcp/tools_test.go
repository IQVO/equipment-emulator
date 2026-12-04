package mcp_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	inboundmcp "github.com/IQVO/equipment-emulator/internal/adapters/inbound/mcp"
	"github.com/IQVO/equipment-emulator/internal/application/engine"
	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

func TestListRobotsReturnsEveryRobotSortedWithItsFaults(t *testing.T) {
	h := newHarness(t)
	got := items(t, h.ok(t, "list_robots", nil))
	if len(got) != 2 || got[0]["serialNumber"] != "R1" || got[1]["serialNumber"] != "R2" {
		t.Fatalf("robots = %+v", got)
	}
	if got[0]["connected"] != true || got[0]["stateOfCharge"] != float64(100) || got[0]["manufacturer"] != "EMU" {
		t.Fatalf("R1 = %+v", got[0])
	}
	if errs, _ := got[0]["errors"].([]any); len(errs) != 0 {
		t.Fatalf("a fresh robot has errors: %+v", got[0])
	}

	h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R2"})
	h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_DISCONNECT", "target": "R1"})
	got = items(t, h.ok(t, "list_robots", nil))
	if got[0]["connected"] != false {
		t.Fatalf("a fault-disconnected robot is reported connected: %+v", got[0])
	}
	errs, _ := got[1]["errors"].([]any)
	if len(errs) != 1 || errs[0].(map[string]any)["type"] != robot.ErrRobotBlocked || errs[0].(map[string]any)["level"] != "CRITICAL" {
		t.Fatalf("R2 errors = %+v", got[1]["errors"])
	}
	if fs, _ := got[1]["faults"].([]any); len(fs) != 1 || fs[0].(map[string]any)["kind"] != "ROBOT_BLOCKED" {
		t.Fatalf("R2 faults = %+v", got[1]["faults"])
	}
}

func TestGetRobotAndUnknownRobot(t *testing.T) {
	h := newHarness(t)
	r := h.ok(t, "get_robot", map[string]any{"serialNumber": "R2"})
	if r["serialNumber"] != "R2" || r["x"] != float64(2) || r["mapId"] != "S1" {
		t.Fatalf("robot = %+v", r)
	}
	failWith(t, h.session, "get_robot", map[string]any{"serialNumber": "R9"}, "robot-not-found")
}

// A field violation (ADR 0009) shows in the robot read model as its own field,
// never as an error: a diagnosis that reads errors alone must miss it.
func TestAFieldViolationShowsInTheRobotReadModelWithoutAnError(t *testing.T) {
	h := newHarness(t)
	if r := h.ok(t, "get_robot", map[string]any{"serialNumber": "R1"}); r["fieldViolation"] != false {
		t.Fatalf("a healthy robot reports a field violation: %+v", r)
	}
	dry := h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_FIELD_VIOLATION", "target": "R1", "dry_run": true})
	if dry["before"] != "no field violation" || dry["after"] != "field violation" {
		t.Fatalf("dry run = %+v", dry)
	}
	h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_FIELD_VIOLATION", "target": "R1"})
	reads := map[string]map[string]any{
		"get_robot":   h.ok(t, "get_robot", map[string]any{"serialNumber": "R1"}),
		"list_robots": items(t, h.ok(t, "list_robots", nil))[0],
	}
	for name, r := range reads {
		if r["fieldViolation"] != true || len(r["errors"].([]any)) != 0 || len(r["faults"].([]any)) != 1 ||
			r["faults"].([]any)[0].(map[string]any)["kind"] != "ROBOT_FIELD_VIOLATION" {
			t.Fatalf("%s = %+v, want fieldViolation true, no error and the fault listed", name, r)
		}
	}
	if a := h.ok(t, "get_asrs", map[string]any{"asrsId": "ASRS1"}); len(a["faults"].([]any)) != 0 {
		t.Fatalf("a robot fault shows on the AS/RS: %+v", a["faults"])
	}
	causes := maps(t, h.ok(t, "explain_robot", map[string]any{"serialNumber": "R1"})["causes"])
	if len(causes) != 1 || !reflect.DeepEqual(causes[0]["explains"], []any{"fieldViolation", "driving"}) {
		t.Fatalf("explains = %+v", causes)
	}
	done := h.ok(t, "clear_fault", map[string]any{"kind": "ROBOT_FIELD_VIOLATION", "target": "R1"})
	if done["after"] != "no field violation" {
		t.Fatalf("clear = %+v", done)
	}
	if r := h.ok(t, "get_robot", map[string]any{"serialNumber": "R1"}); r["fieldViolation"] != false || len(r["faults"].([]any)) != 0 {
		t.Fatalf("after the clear = %+v", r)
	}
}

func TestGetAsrsAndUnknownAsrs(t *testing.T) {
	h := newHarness(t)
	if err := h.eng.PlaceAtPort("ASRS1", "IN1", "C1"); err != nil {
		t.Fatal(err)
	}
	h.ok(t, "inject_fault", map[string]any{"kind": "ASRS_UNIT", "target": "ASRS1", "aisle": 2})
	a := h.ok(t, "get_asrs", map[string]any{"asrsId": "ASRS1"})
	if a["id"] != "ASRS1" || a["ports"].(map[string]any)["IN1"] != "C1" {
		t.Fatalf("asrs = %+v", a)
	}
	if units, _ := a["units"].([]any); len(units) != 2 {
		t.Fatalf("units = %+v", a["units"])
	}
	if fs, _ := a["faults"].([]any); len(fs) != 1 || fs[0].(map[string]any)["aisle"] != float64(2) {
		t.Fatalf("faults = %+v", a["faults"])
	}
	failWith(t, h.session, "get_asrs", map[string]any{"asrsId": "NOPE"}, "asrs-not-found")
}

func TestListFaultsAndGetClock(t *testing.T) {
	h := newHarness(t)
	if got := items(t, h.ok(t, "list_faults", nil)); len(got) != 0 {
		t.Fatalf("faults = %+v", got)
	}
	h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_BATTERY", "target": "R1", "value": 12.5})
	h.ok(t, "inject_fault", map[string]any{"kind": "ASRS_NO_READ", "target": "ASRS1", "port": "OUT1"})
	got := items(t, h.ok(t, "list_faults", nil))
	if len(got) != 2 || got[0]["kind"] != "ASRS_NO_READ" || got[0]["port"] != "OUT1" || got[1]["kind"] != "ROBOT_BATTERY" || got[1]["value"] != 12.5 {
		t.Fatalf("faults = %+v", got)
	}
	if _, has := got[1]["port"]; has {
		t.Fatalf("an unused field is present: %+v", got[1])
	}

	if err := h.eng.Step(context.Background(), 90*time.Second); err != nil {
		t.Fatal(err)
	}
	c := h.ok(t, "get_clock", nil)
	if c["simulatedTime"] != "2026-12-02T08:01:30Z" || c["speed"] != float64(10) {
		t.Fatalf("clock = %+v", c)
	}
}

func TestInjectFaultDryRunReturnsTheChangeAndChangesNothing(t *testing.T) {
	h := newHarness(t)
	dry := h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1", "dry_run": true})
	if dry["dryRun"] != true || dry["applied"] != false || dry["changed"] != true || dry["op"] != "inject" ||
		dry["before"] != "not blocked" || dry["after"] != "blocked" {
		t.Fatalf("dry run = %+v", dry)
	}
	if effects, _ := dry["effects"].([]any); len(effects) != 1 {
		t.Fatalf("effects = %+v", dry["effects"])
	}
	if len(h.eng.ActiveFaults()) != 0 || len(h.eng.Robots()[0].Errors) != 0 || len(h.rec.states) != 0 {
		t.Fatal("a dry run changed the world")
	}
}

func TestInjectFaultAppliesWhatTheDryRunProposed(t *testing.T) {
	h := newHarness(t)
	args := map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1"}
	dry := h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1", "dry_run": true})
	done := h.ok(t, "inject_fault", args)
	if done["applied"] != true || done["dryRun"] != false || done["before"] != dry["before"] || done["after"] != dry["after"] {
		t.Fatalf("applied = %+v, dry = %+v", done, dry)
	}
	if len(h.eng.ActiveFaults()) != 1 {
		t.Fatal("the fault was not applied")
	}
}

func TestClearFaultDryRunAndApply(t *testing.T) {
	h := newHarness(t)
	h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_DISCONNECT", "target": "R1"})
	dry := h.ok(t, "clear_fault", map[string]any{"kind": "ROBOT_DISCONNECT", "target": "R1", "dry_run": true})
	if dry["op"] != "clear" || dry["before"] != "disconnected" || dry["after"] != "connected" || dry["applied"] != false {
		t.Fatalf("dry run = %+v", dry)
	}
	if !h.eng.IsDisconnected("R1") {
		t.Fatal("a dry run cleared the fault")
	}
	done := h.ok(t, "clear_fault", map[string]any{"kind": "ROBOT_DISCONNECT", "target": "R1"})
	if done["applied"] != true || h.eng.IsDisconnected("R1") || len(h.eng.ActiveFaults()) != 0 {
		t.Fatalf("clear = %+v", done)
	}
	again := h.ok(t, "clear_fault", map[string]any{"kind": "ROBOT_DISCONNECT", "target": "R1"})
	if again["changed"] != false {
		t.Fatalf("clearing a clear fault must report changed=false: %+v", again)
	}
}

func TestInjectAndClearRejectBadInput(t *testing.T) {
	h := newHarness(t)
	cases := []struct {
		name string
		tool string
		args map[string]any
		want string
	}{
		{"unknown kind", "inject_fault", map[string]any{"kind": "ROBOT_EXPLODES", "target": "R1"}, "unknown-fault-kind"},
		{"unknown kind dry", "inject_fault", map[string]any{"kind": "ROBOT_EXPLODES", "target": "R1", "dry_run": true}, "unknown-fault-kind"},
		{"unknown kind clear", "clear_fault", map[string]any{"kind": "nope", "target": "R1"}, "unknown-fault-kind"},
		{"unknown robot", "inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R9"}, "robot-not-found"},
		{"unknown robot dry", "inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R9", "dry_run": true}, "robot-not-found"},
		{"unknown robot clear", "clear_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R9"}, "robot-not-found"},
		{"field violation unknown robot", "inject_fault", map[string]any{"kind": "ROBOT_FIELD_VIOLATION", "target": "R9"}, "robot-not-found"},
		{"unknown asrs", "inject_fault", map[string]any{"kind": "ASRS_UNIT", "target": "NOPE", "aisle": 1}, "asrs-not-found"},
		{"bad aisle", "inject_fault", map[string]any{"kind": "ASRS_UNIT", "target": "ASRS1", "aisle": 9}, "invalid-position"},
		{"unit without aisle", "inject_fault", map[string]any{"kind": "ASRS_UNIT", "target": "ASRS1"}, "bad-request"},
		{"no-read without port", "inject_fault", map[string]any{"kind": "ASRS_NO_READ", "target": "ASRS1"}, "bad-request"},
		{"no-read unknown port", "inject_fault", map[string]any{"kind": "ASRS_NO_READ", "target": "ASRS1", "port": "ZZ"}, "unknown-port"},
		{"no-read on an input port", "inject_fault", map[string]any{"kind": "ASRS_NO_READ", "target": "ASRS1", "port": "IN1"}, "wrong-port-kind"},
		{"battery without value", "inject_fault", map[string]any{"kind": "ROBOT_BATTERY", "target": "R1"}, "bad-request"},
		{"battery out of range", "inject_fault", map[string]any{"kind": "ROBOT_BATTERY", "target": "R1", "value": 101}, "bad-request"},
		{"battery negative", "inject_fault", map[string]any{"kind": "ROBOT_BATTERY", "target": "R1", "value": -1}, "bad-request"},
		{"empty target", "inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": ""}, "bad-request"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) { failWith(t, h.session, tc.tool, tc.args, tc.want) })
	}
	if len(h.eng.ActiveFaults()) != 0 {
		t.Fatalf("a refused call changed the world: %+v", h.eng.ActiveFaults())
	}
}

func TestResetWorldNeedsAnExplicitConfirm(t *testing.T) {
	h := newHarness(t)
	h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1"})
	if err := h.eng.PlaceAtPort("ASRS1", "IN1", "C1"); err != nil {
		t.Fatal(err)
	}
	failWith(t, h.session, "reset_world", nil, "confirmation-required")
	failWith(t, h.session, "reset_world", map[string]any{"confirm": false}, "confirmation-required")
	if len(h.eng.ActiveFaults()) != 1 {
		t.Fatal("an unconfirmed reset changed the world")
	}

	dry := h.ok(t, "reset_world", map[string]any{"dry_run": true})
	if dry["dryRun"] != true || dry["applied"] != false || dry["robots"] != float64(2) || dry["asrs"] != float64(1) ||
		dry["containersDiscarded"] != float64(1) || len(dry["faultsCleared"].([]any)) != 1 {
		t.Fatalf("dry run = %+v", dry)
	}
	if len(h.eng.ActiveFaults()) != 1 {
		t.Fatal("a dry run reset the world")
	}

	done := h.ok(t, "reset_world", map[string]any{"confirm": true})
	if done["applied"] != true || len(h.eng.ActiveFaults()) != 0 {
		t.Fatalf("reset = %+v", done)
	}
	if v, _ := h.eng.Asrs("ASRS1"); v.Ports["IN1"] != "" {
		t.Fatalf("rack survived: %+v", v)
	}
}

// fakeEmulator lets a test script the engine's answers (an unexpected error, a
// publish failure after the change was applied).
type fakeEmulator struct {
	apply     func(engine.Fault, bool) (engine.FaultChange, error)
	reset     func(bool) (engine.ResetPlan, error)
	scenarios func() ([]engine.Scenario, error)
	run       func(string, bool) (engine.RunPlan, error)
	result    func(string) (engine.RunResult, error)
}

func (fakeEmulator) Robots() []robot.State         { return nil }
func (fakeEmulator) IsDisconnected(string) bool    { return false }
func (fakeEmulator) Asrs(string) (asrs.View, bool) { return asrs.View{}, false }
func (fakeEmulator) ActiveFaults() []engine.Fault  { return nil }
func (fakeEmulator) Clock() engine.ClockView       { return engine.ClockView{} }
func (f fakeEmulator) ApplyFault(_ context.Context, fl engine.Fault, dry bool) (engine.FaultChange, error) {
	return f.apply(fl, dry)
}
func (f fakeEmulator) ResetWorld(_ context.Context, dry bool) (engine.ResetPlan, error) {
	return f.reset(dry)
}
func (f fakeEmulator) Scenarios() ([]engine.Scenario, error) { return f.scenarios() }
func (f fakeEmulator) RunScenario(name string, dry bool) (engine.RunPlan, error) {
	return f.run(name, dry)
}
func (f fakeEmulator) ScenarioResult(id string) (engine.RunResult, error) { return f.result(id) }
func (fakeEmulator) ScenarioRuns() []engine.RunSummary                    { return nil }
func (fakeEmulator) Causes(string) []engine.Cause                         { return nil }

func TestUnexpectedErrorsAreGenericAndAppliedButUnpublishedIsSaid(t *testing.T) {
	fake := fakeEmulator{
		apply: func(f engine.Fault, _ bool) (engine.FaultChange, error) {
			if f.Target == "R1" {
				return engine.FaultChange{Fault: f, Applied: true}, errors.New("dial tcp 10.0.0.7:1883: refused")
			}
			return engine.FaultChange{}, errors.New("secret detail tcp://broker:1883")
		},
		reset: func(bool) (engine.ResetPlan, error) { return engine.ResetPlan{}, engine.ErrNoWorld },
	}
	session := connectSession(t, inboundmcp.Deps{Emulator: fake})

	res := call(t, session, "inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1"})
	if !res.IsError || !strings.HasPrefix(text(res), "command-not-applied: ") || strings.Contains(text(res), "10.0.0.7") {
		t.Fatalf("applied-but-unpublished = %q", text(res))
	}
	res = call(t, session, "inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R2"})
	if !res.IsError || !strings.HasPrefix(text(res), "internal-error: ") || strings.Contains(text(res), "secret") {
		t.Fatalf("unexpected error = %q", text(res))
	}
	res = call(t, session, "reset_world", map[string]any{"confirm": true})
	if !res.IsError || !strings.HasPrefix(text(res), "internal-error: ") {
		t.Fatalf("reset error = %q", text(res))
	}
	res = call(t, session, "clear_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R2"})
	if !res.IsError {
		t.Fatalf("clear error = %q", text(res))
	}
}
