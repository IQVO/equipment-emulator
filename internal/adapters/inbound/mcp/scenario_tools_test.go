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
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// The scenario tools and the ground truth of diagnosis (ADR 0008): list_scenarios,
// run_scenario, get_scenario_result and explain_robot, plus the causes on get_asrs.

func fp(v float64) *float64 { return &v }

// eq reports a difference between what a tool answered and what the test expects.
func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

// pick returns the named fields of one answer, in order, for one comparison.
func pick(m map[string]any, keys ...string) []any {
	out := make([]any, 0, len(keys))
	for _, k := range keys {
		out = append(out, m[k])
	}
	return out
}

// scenarioWorld is testWorld with scenarios; R1 can charge.
func scenarioWorld() engine.World {
	w := testWorld
	w.Robots = append([]engine.RobotSpec{}, w.Robots...)
	w.Robots[0].ChargePerSecond = 1
	w.Scenarios = []engine.ScenarioSpec{
		{Name: "block-and-clear", Description: "R1 is blocked for 20 s", Seed: 7, Steps: []engine.ScenarioStepSpec{
			{AtSimSeconds: fp(5), Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
			{AtSimSeconds: fp(25), Kind: "clear_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
		}},
		{Name: "hold-aisle", Steps: []engine.ScenarioStepSpec{
			{AtSimSeconds: fp(1), Kind: "inject_fault", FaultKind: "ASRS_UNIT", Target: "ASRS1", Aisle: 2},
			{AtSimSeconds: fp(4), Kind: "clear_fault", FaultKind: "ASRS_UNIT", Target: "ASRS1", Aisle: 2},
		}},
		{Name: "low-battery", Steps: []engine.ScenarioStepSpec{
			{AtSimSeconds: fp(1), Kind: "inject_fault", FaultKind: "ROBOT_BATTERY", Target: "R2", Value: fp(8)},
			{AtSimSeconds: fp(2), Kind: "clear_fault", FaultKind: "ROBOT_BATTERY", Target: "R2"},
		}},
	}
	return w
}

func (h *harness) tick(t *testing.T, n int) {
	t.Helper()
	for range n {
		if err := h.eng.Step(context.Background(), time.Second); err != nil {
			t.Fatal(err)
		}
	}
}

func maps(t *testing.T, v any) []map[string]any {
	t.Helper()
	raw, _ := v.([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.(map[string]any))
	}
	return out
}

func TestListScenariosDescribesEachTimeline(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	out := h.ok(t, "list_scenarios", nil)
	got := items(t, out)
	eq(t, "scenarios", len(got), 3)
	eq(t, "scenario 1", pick(got[0], "name", "description", "seed", "durationSimSeconds", "settleSimSeconds"),
		[]any{"block-and-clear", "R1 is blocked for 20 s", float64(7), float64(25), float64(30)})
	steps := maps(t, got[0]["steps"])
	eq(t, "steps", len(steps), 2)
	eq(t, "step 1", pick(steps[0], "step", "atSimSeconds", "op"), []any{float64(1), float64(5), "inject_fault"})
	eq(t, "step 2 op", steps[1]["op"], "clear_fault")
	eq(t, "step 1 fault", pick(steps[0]["fault"].(map[string]any), "kind", "target"), []any{"ROBOT_BLOCKED", "R1"})
	eq(t, "step 2 fault target", steps[1]["fault"].(map[string]any)["target"], "R1")
	// a clear step carries no battery value
	bat := maps(t, got[2]["steps"])
	eq(t, "battery inject value", bat[0]["fault"].(map[string]any)["value"], float64(8))
	_, hasValue := bat[1]["fault"].(map[string]any)["value"]
	eq(t, "a clear step shows a value", hasValue, false)
	eq(t, "recent runs", len(maps(t, out["recentRuns"])), 0)
}

func TestListScenariosOfAWorldWithoutAnyIsAnEmptyList(t *testing.T) {
	h := newHarness(t)
	out := h.ok(t, "list_scenarios", nil)
	if raw, ok := out["items"].([]any); !ok || len(raw) != 0 {
		t.Fatalf("items = %#v, want []", out["items"])
	}
}

func TestRunScenarioDryRunReturnsTheExactTimelineAndChangesNothing(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	h.tick(t, 3)
	dry := h.ok(t, "run_scenario", map[string]any{"scenario": "block-and-clear", "dry_run": true})
	eq(t, "dry run", pick(dry, "dryRun", "applied", "canStart", "scenario", "seed", "startsAt", "durationSimSeconds"),
		[]any{true, false, true, "block-and-clear", float64(7), "2026-12-02T08:00:03Z", float64(25)})
	eq(t, "run id of a dry run", dry["runId"], nil)
	tl := maps(t, dry["timeline"])
	eq(t, "timeline", len(tl), 2)
	eq(t, "step 1", pick(tl[0], "at", "atSimSeconds"), []any{"2026-12-02T08:00:08Z", float64(5)})
	eq(t, "step 2", pick(tl[1], "at", "op"), []any{"2026-12-02T08:00:28Z", "clear_fault"})
	h.tick(t, 40)
	eq(t, "the world after a dry run", []int{len(h.eng.ActiveFaults()), len(h.eng.Causes("R1")), len(h.eng.ScenarioRuns())}, []int{0, 0, 0})
	failWith(t, h.session, "get_scenario_result", map[string]any{"runId": "run-1"}, "scenario-run-not-found")

	// the real call executes exactly the timeline the dry run described
	real := h.ok(t, "run_scenario", map[string]any{"scenario": "block-and-clear"})
	eq(t, "real run", pick(real, "applied", "dryRun", "runId"), []any{true, false, "run-1"})
	h.tick(t, 30)
	res := h.ok(t, "get_scenario_result", map[string]any{"runId": "run-1"})
	eq(t, "steps run", stepSignatures(t, maps(t, res["steps"])), stepSignatures(t, tl))
}

// stepSignatures names each step by its op, fault kind and target.
func stepSignatures(t *testing.T, steps []map[string]any) []string {
	t.Helper()
	var out []string
	for _, s := range steps {
		f := s["fault"].(map[string]any)
		out = append(out, strings.Join([]string{s["op"].(string), f["kind"].(string), f["target"].(string)}, " "))
	}
	return out
}

func TestRunScenarioIsOneAtATimeAndSaysWhichRunIsInTheWay(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	first := h.ok(t, "run_scenario", map[string]any{"scenario": "block-and-clear"})
	res := call(t, h.session, "run_scenario", map[string]any{"scenario": "hold-aisle"})
	if !res.IsError || !strings.HasPrefix(text(res), "scenario-already-running: ") || !strings.Contains(text(res), first["runId"].(string)) {
		t.Fatalf("a second run = %q", text(res))
	}
	dry := h.ok(t, "run_scenario", map[string]any{"scenario": "hold-aisle", "dry_run": true})
	if dry["canStart"] != false || dry["activeRunId"] != first["runId"] || dry["applied"] != false {
		t.Fatalf("a dry run beside a running one = %+v", dry)
	}
	h.tick(t, 30)
	h.ok(t, "run_scenario", map[string]any{"scenario": "hold-aisle"}) // free again
}

func TestRunScenarioRefusesBadInput(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	failWith(t, h.session, "run_scenario", map[string]any{"scenario": "nope"}, "scenario-not-found")
	failWith(t, h.session, "run_scenario", map[string]any{"scenario": "nope", "dry_run": true}, "scenario-not-found")
	failWith(t, h.session, "run_scenario", map[string]any{"scenario": ""}, "bad-request")
	failWith(t, h.session, "get_scenario_result", map[string]any{"runId": ""}, "bad-request")
	failWith(t, h.session, "get_scenario_result", map[string]any{"runId": "run-99"}, "scenario-run-not-found")
	if len(h.eng.ScenarioRuns()) != 0 {
		t.Fatal("a refused call started a run")
	}
}

// The whole result of the plan's verification: a robot is blocked and cleared by a scenario.
func TestGetScenarioResultReportsWhatTheEmulatorObserved(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	h.tick(t, 2)
	id := h.ok(t, "run_scenario", map[string]any{"scenario": "block-and-clear"})["runId"].(string)
	p := h.ok(t, "get_scenario_result", map[string]any{"runId": id})
	eq(t, "pending", pick(p, "status", "scenario", "seed", "startedAt"), []any{"pending", "block-and-clear", float64(7), "2026-12-02T08:00:02Z"})
	_, hasVerdict := p["verdict"]
	eq(t, "a pending run has a verdict", hasVerdict, false)
	h.tick(t, 6)
	eq(t, "running", h.ok(t, "get_scenario_result", map[string]any{"runId": id})["status"], "running")
	errs := h.eng.Robots()[0].Errors
	if len(errs) != 1 || errs[0].Type != robot.ErrRobotBlocked {
		t.Fatalf("the scenario did not block R1: %+v", errs)
	}
	order := robot.Order{ID: "o-1", Nodes: []robot.Node{{ID: "a", Released: true, Pos: robot.Position{MapID: "S1"}}}}
	if err := h.eng.HandleOrder(context.Background(), "R1", order); err != nil {
		t.Fatalf("order: %v", err)
	}
	h.tick(t, 25)

	r := h.ok(t, "get_scenario_result", map[string]any{"runId": id})
	eq(t, "done", pick(r, "status", "finishedAt", "elapsedSimSeconds", "truncated"), []any{"done", "2026-12-02T08:00:27Z", float64(25), false})
	verdict := r["verdict"].(map[string]any)
	eq(t, "verdict", pick(verdict, "pass"), []any{true})
	eq(t, "reasons", len(verdict["reasons"].([]any)), 0)
	checkResultSteps(t, maps(t, r["steps"]))
	checkResultOrders(t, maps(t, r["ordersReceived"]))
	checkResultTransitions(t, maps(t, r["stateTransitions"]))
	checkResultFault(t, maps(t, r["faults"]), id)
	eq(t, "interventions", len(maps(t, r["interventions"])), 0)
}

func checkResultSteps(t *testing.T, steps []map[string]any) {
	t.Helper()
	eq(t, "steps", len(steps), 2)
	eq(t, "step 1", pick(steps[0], "executed", "executedAtSimSeconds", "executedAt", "changed"), []any{true, float64(5), "2026-12-02T08:00:07Z", true})
	eq(t, "step 2 executed at", steps[1]["executedAtSimSeconds"], float64(25))
}

// every robot is listed, one with no orders too
func checkResultOrders(t *testing.T, orders []map[string]any) {
	t.Helper()
	eq(t, "robots", len(orders), 2)
	eq(t, "R1", pick(orders[0], "serialNumber", "count", "accepted"), []any{"R1", float64(1), float64(1)})
	eq(t, "R2", pick(orders[1], "serialNumber", "count"), []any{"R2", float64(0)})
	o := maps(t, orders[0]["orders"])[0]
	eq(t, "order", pick(o, "orderId", "outcome", "atSimSeconds"), []any{"o-1", "accepted", float64(6)})
	if orders[1]["orders"] == nil {
		t.Error("an empty order list must be [] not null")
	}
}

func checkResultTransitions(t *testing.T, tr []map[string]any) {
	t.Helper()
	eq(t, "transitions", len(tr), 2)
	eq(t, "transition 1", pick(tr[0], "subject", "id", "from", "to", "atSimSeconds", "at"),
		[]any{"robot", "R1", "IDLE", "ERROR:ROBOT_BLOCKED", float64(5), "2026-12-02T08:00:07Z"})
	eq(t, "transition 2 to", tr[1]["to"], "IDLE")
}

func checkResultFault(t *testing.T, faults []map[string]any, runID string) {
	t.Helper()
	eq(t, "faults", len(faults), 1)
	f := faults[0]
	eq(t, "fault kind", f["fault"].(map[string]any)["kind"], "ROBOT_BLOCKED")
	eq(t, "time to recovery", pick(f, "effectObserved", "recovered", "timeToRecoverySimSeconds", "recoveryLagSimSeconds", "injectedAtSimSeconds"),
		[]any{true, true, float64(20), float64(0), float64(5)})
	eq(t, "injected by", pick(f["injectedBy"].(map[string]any), "kind", "scenario", "runId", "step"), []any{"scenario", "block-and-clear", runID, float64(1)})
}

func TestAFailedRunHasAFailingVerdictWithReasons(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	id := h.ok(t, "run_scenario", map[string]any{"scenario": "low-battery"})["runId"].(string)
	h.tick(t, 40) // nobody recharges R2 within the 30 s settle time
	r := h.ok(t, "get_scenario_result", map[string]any{"runId": id})
	v := r["verdict"].(map[string]any)
	reasons := v["reasons"].([]any)
	if r["status"] != "done" || v["pass"] != false || len(reasons) != 1 || !strings.Contains(reasons[0].(string), "ROBOT_BATTERY") {
		t.Fatalf("result = %+v", r)
	}
	f := maps(t, r["faults"])[0]
	if f["recovered"] != false {
		t.Fatalf("fault = %+v", f)
	}
	for _, k := range []string{"recoveredAt", "timeToRecoverySimSeconds"} {
		if _, has := f[k]; has {
			t.Fatalf("an unrecovered fault reports %s: %+v", k, f)
		}
	}
}

func TestAnAsrsUnitScenarioShowsTheUnitTransitions(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	id := h.ok(t, "run_scenario", map[string]any{"scenario": "hold-aisle"})["runId"].(string)
	h.tick(t, 6)
	r := h.ok(t, "get_scenario_result", map[string]any{"runId": id})
	tr := maps(t, r["stateTransitions"])
	if len(tr) != 2 || tr[0]["subject"] != "asrs-unit" || tr[0]["id"] != "ASRS1/A2" || tr[0]["to"] != "HELD" || tr[1]["to"] != "IDLE" {
		t.Fatalf("transitions = %+v", tr)
	}
}

func TestListScenariosNamesTheRecentRuns(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	h.ok(t, "run_scenario", map[string]any{"scenario": "hold-aisle"})
	h.tick(t, 8)
	h.ok(t, "run_scenario", map[string]any{"scenario": "block-and-clear"})
	runs := maps(t, h.ok(t, "list_scenarios", nil)["recentRuns"])
	if len(runs) != 2 || runs[0]["runId"] != "run-2" || runs[0]["scenario"] != "block-and-clear" || runs[0]["status"] != "pending" ||
		runs[1]["runId"] != "run-1" || runs[1]["status"] != "done" {
		t.Fatalf("recent runs = %+v", runs)
	}
}

func TestResetWorldDiscardsTheScenarioHistoryAndSaysSo(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	h.ok(t, "run_scenario", map[string]any{"scenario": "hold-aisle"})
	h.tick(t, 8)
	h.ok(t, "run_scenario", map[string]any{"scenario": "block-and-clear"})
	h.tick(t, 6)
	dry := h.ok(t, "reset_world", map[string]any{"dry_run": true})
	if dry["scenarioRunsDiscarded"] != float64(2) || dry["scenarioRunAborted"] != "run-2" {
		t.Fatalf("dry reset = %+v", dry)
	}
	h.ok(t, "get_scenario_result", map[string]any{"runId": "run-1"}) // a dry run keeps them
	done := h.ok(t, "reset_world", map[string]any{"confirm": true})
	if done["scenarioRunsDiscarded"] != float64(2) || done["scenarioRunAborted"] != "run-2" {
		t.Fatalf("reset = %+v", done)
	}
	failWith(t, h.session, "get_scenario_result", map[string]any{"runId": "run-1"}, "scenario-run-not-found")
	if id := h.ok(t, "run_scenario", map[string]any{"scenario": "hold-aisle"})["runId"]; id != "run-3" {
		t.Fatalf("run id after a reset = %v", id)
	}
}

// --- ground truth: explain_robot and the causes on get_asrs --------------------

func TestExplainRobotNamesAManuallyInjectedCause(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	h.tick(t, 4)
	h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1"})
	h.tick(t, 1)
	out := h.ok(t, "explain_robot", map[string]any{"serialNumber": "R1"})
	causes := maps(t, out["causes"])
	if out["serialNumber"] != "R1" || out["injected"] != true || len(causes) != 1 {
		t.Fatalf("explain = %+v", out)
	}
	c := causes[0]
	src := c["source"].(map[string]any)
	if c["active"] != true || c["injectedAt"] != "2026-12-02T08:00:04Z" || src["kind"] != "manual" || src["via"] != "mcp" ||
		c["fault"].(map[string]any)["kind"] != "ROBOT_BLOCKED" {
		t.Fatalf("cause = %+v", c)
	}
	explains := c["explains"].([]any)
	if len(explains) != 2 || explains[0] != "errors[ROBOT_BLOCKED]" || explains[1] != "driving" {
		t.Fatalf("explains = %+v", explains)
	}
	if s := out["summary"].(string); !strings.Contains(s, "ROBOT_BLOCKED") || !strings.Contains(s, "manual") {
		t.Fatalf("summary = %q", s)
	}
}

func TestExplainRobotNamesTheScenarioAndStep(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	id := h.ok(t, "run_scenario", map[string]any{"scenario": "block-and-clear"})["runId"].(string)
	h.tick(t, 6)
	c := maps(t, h.ok(t, "explain_robot", map[string]any{"serialNumber": "R1"})["causes"])[0]
	src := c["source"].(map[string]any)
	if src["kind"] != "scenario" || src["scenario"] != "block-and-clear" || src["runId"] != id || src["step"] != float64(1) || c["injectedAt"] != "2026-12-02T08:00:05Z" {
		t.Fatalf("cause = %+v", c)
	}
	if _, has := src["via"]; has {
		t.Fatalf("a scenario source carries a surface: %+v", src)
	}
	// after the clear step the cause is history, with who cleared it
	h.tick(t, 25)
	out := h.ok(t, "explain_robot", map[string]any{"serialNumber": "R1"})
	c = maps(t, out["causes"])[0]
	by := c["clearedBy"].(map[string]any)
	if out["injected"] != false || c["active"] != false || c["clearedAt"] != "2026-12-02T08:00:25Z" || by["step"] != float64(2) {
		t.Fatalf("after the clear: %+v", out)
	}
	if s := out["summary"].(string); !strings.Contains(s, "no injected fault acts") {
		t.Fatalf("summary = %q", s)
	}
}

func TestExplainRobotSaysWhenNothingWasInjected(t *testing.T) {
	h := newHarness(t)
	out := h.ok(t, "explain_robot", map[string]any{"serialNumber": "R2"})
	if out["injected"] != false || len(out["causes"].([]any)) != 0 || !strings.Contains(out["summary"].(string), "its own") {
		t.Fatalf("explain = %+v", out)
	}
	failWith(t, h.session, "explain_robot", map[string]any{"serialNumber": "R9"}, "robot-not-found")
	failWith(t, h.session, "explain_robot", map[string]any{"serialNumber": ""}, "robot-not-found")
}

func TestExplainRobotListsTheStateFieldsEachKindExplains(t *testing.T) {
	h := newHarness(t)
	h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_BATTERY", "target": "R1", "value": 0})
	h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_DISCONNECT", "target": "R1"})
	got := map[string][]any{}
	for _, c := range maps(t, h.ok(t, "explain_robot", map[string]any{"serialNumber": "R1"})["causes"]) {
		got[c["fault"].(map[string]any)["kind"].(string)] = c["explains"].([]any)
	}
	if !reflect.DeepEqual(got["ROBOT_BATTERY"], []any{"stateOfCharge", "errors[BATTERY_EMPTY]"}) || !reflect.DeepEqual(got["ROBOT_DISCONNECT"], []any{"connected"}) {
		t.Fatalf("explains = %+v", got)
	}
	h.ok(t, "inject_fault", map[string]any{"kind": "ROBOT_BATTERY", "target": "R2", "value": 40})
	c := maps(t, h.ok(t, "explain_robot", map[string]any{"serialNumber": "R2"})["causes"])[0]
	if !reflect.DeepEqual(c["explains"], []any{"stateOfCharge"}) {
		t.Fatalf("a battery fault above zero explains only the charge: %+v", c)
	}
}

func TestGetAsrsCarriesTheGroundTruthOfItsFaults(t *testing.T) {
	h := newHarnessWith(t, scenarioWorld())
	h.tick(t, 1)
	h.ok(t, "inject_fault", map[string]any{"kind": "ASRS_UNIT", "target": "ASRS1", "aisle": 2})
	h.ok(t, "inject_fault", map[string]any{"kind": "ASRS_NO_READ", "target": "ASRS1", "port": "OUT1"})
	a := h.ok(t, "get_asrs", map[string]any{"asrsId": "ASRS1"})
	causes := map[string]map[string]any{}
	for _, c := range maps(t, a["causes"]) {
		causes[c["fault"].(map[string]any)["kind"].(string)] = c
	}
	if len(causes) != 2 {
		t.Fatalf("causes = %+v", a["causes"])
	}
	unit := causes["ASRS_UNIT"]
	if unit["active"] != true || unit["injectedAt"] != "2026-12-02T08:00:01Z" || unit["source"].(map[string]any)["via"] != "mcp" ||
		!reflect.DeepEqual(unit["explains"], []any{"units[A2].state"}) {
		t.Fatalf("unit cause = %+v", unit)
	}
	if nr := causes["ASRS_NO_READ"]; len(nr["explains"].([]any)) != 1 || !strings.Contains(nr["explains"].([]any)[0].(string), "OUT1") {
		t.Fatalf("no-read cause = %+v", nr)
	}
	if empty := h.ok(t, "get_asrs", map[string]any{"asrsId": "ASRS1"}); len(empty["causes"].([]any)) != 2 {
		t.Fatal("causes must stay on the AS/RS")
	}
}

func TestNewToolsReportEngineErrorsGenerically(t *testing.T) {
	boom := errors.New("dial tcp 10.0.0.7:1883: refused")
	fake := fakeEmulator{
		scenarios: func() ([]engine.Scenario, error) { return nil, boom },
		run:       func(string, bool) (engine.RunPlan, error) { return engine.RunPlan{}, engine.ErrNoWorld },
		result:    func(string) (engine.RunResult, error) { return engine.RunResult{}, boom },
	}
	session := connectSession(t, inboundmcp.Deps{Emulator: fake})
	for name, args := range map[string]map[string]any{
		"list_scenarios":      nil,
		"run_scenario":        {"scenario": "x"},
		"get_scenario_result": {"runId": "run-1"},
	} {
		res := call(t, session, name, args)
		if !res.IsError || !strings.HasPrefix(text(res), "internal-error: ") || strings.Contains(text(res), "10.0.0.7") {
			t.Fatalf("%s = %q", name, text(res))
		}
	}
}
