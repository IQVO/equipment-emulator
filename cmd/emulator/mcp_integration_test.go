//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	pahomqtt "github.com/eclipse/paho.mqtt.golang"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/IQVO/equipment-emulator/internal/adapters/mqtt"
	"github.com/IQVO/equipment-emulator/internal/application/engine"
)

func startBroker(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{Started: true,
		ContainerRequest: testcontainers.ContainerRequest{
			Image: "eclipse-mosquitto:2.0.20", ExposedPorts: []string{"1883/tcp"},
			Cmd:        []string{"mosquitto", "-c", "/mosquitto-no-auth.conf"},
			WaitingFor: wait.ForListeningPort("1883/tcp"),
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Terminate(ctx) })
	host, _ := c.Host(ctx)
	port, _ := c.MappedPort(ctx, "1883")
	return fmt.Sprintf("tcp://%s:%s", host, port.Port())
}

// vdaState is the part of a VDA 5050 state message this test reads.
type vdaState struct {
	Errors []struct {
		ErrorType  string `json:"errorType"`
		ErrorLevel string `json:"errorLevel"`
	} `json:"errors"`
	Driving     bool `json:"driving"`
	SafetyState struct {
		ActiveEmergencyStop string `json:"activeEmergencyStop"`
		FieldViolation      bool   `json:"fieldViolation"`
	} `json:"safetyState"`
}

func (s vdaState) has(errorType string) bool {
	for _, e := range s.Errors {
		if e.ErrorType == errorType {
			return true
		}
	}
	return false
}

// states collects every VDA 5050 state (and connection) message of one robot.
type states struct {
	mu    sync.Mutex
	state []vdaState
	conn  []string
}

func (s *states) latest() (vdaState, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.state) == 0 {
		return vdaState{}, false
	}
	return s.state[len(s.state)-1], true
}

func (s *states) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.state)
}

// waitFor polls until pred holds for the latest state.
func (s *states) waitFor(t *testing.T, what string, pred func(vdaState) bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := s.latest(); ok && pred(st) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	st, _ := s.latest()
	t.Fatalf("timed out waiting for %s; latest state over MQTT: %+v", what, st)
}

// TestInjectAndClearRobotFaultOverMCPShowsInVDA5050State is the wave-2 proof of
// EE-M1/EE-M2: an agent injects a robot fault over MCP (dry run first), the
// robot's VDA 5050 state shows the error on the broker, clearing the fault over
// MCP makes the state recover. Everything is wired as cmd/emulator wires it: the
// real robot gateway, the real engine, the real MCP listener; only the process
// boundary and the tick loop are the test's.
func TestInjectAndClearRobotFaultOverMCPShowsInVDA5050State(t *testing.T) {
	url := startBroker(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := engine.World{Robots: []engine.RobotSpec{{Manufacturer: "EMU", SerialNumber: "R1", MapID: "S1", Speed: 1, ActionSeconds: 0.1}}}
	clock, robots, systems, nodes, err := w.Build(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.Default()
	px := &proxy{}
	rg, err := mqtt.NewRobotGateway(url, []mqtt.RobotIdentity{{Manufacturer: "EMU", SerialNumber: "R1"}}, px, clock.Now, log)
	if err != nil {
		t.Fatal(err)
	}
	defer rg.Close()
	eng := engine.New(clock, robots, systems, nodes, rg, mqtt.AsrsRouter{})
	eng.Configure(w, 1)
	px.set(eng)

	// the WCS side: subscribe before the robot announces itself
	got := &states{}
	wcs, err := mqtt.Connect(url, "test-wcs", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for topic, handle := range map[string]pahomqtt.MessageHandler{
		"vda5050/v3/EMU/R1/state": func(_ pahomqtt.Client, m pahomqtt.Message) {
			var st vdaState
			if json.Unmarshal(m.Payload(), &st) == nil {
				got.mu.Lock()
				got.state = append(got.state, st)
				got.mu.Unlock()
			}
		},
	} {
		if tok := wcs.Subscribe(topic, 1, handle); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
			t.Fatalf("subscribe %s: %v", topic, tok.Error())
		}
	}

	if err := rg.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := eng.Announce(ctx); err != nil {
		t.Fatal(err)
	}
	go func() {
		for ctx.Err() == nil {
			_ = eng.Step(ctx, 100*time.Millisecond)
			time.Sleep(50 * time.Millisecond)
		}
	}()

	// the MCP listener, over the same engine
	srv := httptest.NewServer(newMCPServer(":0", eng, log, "equipment-emulator").Handler)
	defer srv.Close()
	client := sdk.NewClient(&sdk.Implementation{Name: "agent", Version: "0"}, nil)
	session, err := client.Connect(ctx, &sdk.StreamableClientTransport{Endpoint: srv.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatalf("connect MCP: %v", err)
	}
	defer session.Close()
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s %v: err %v, result %+v", name, args, err, res)
		}
		sc, _ := res.StructuredContent.(map[string]any)
		sc = plainJSON(sc) // numbers as float64 (go-sdk 1.9)
		return sc
	}

	// baseline: the announced state reports no error
	got.waitFor(t, "the announced state without errors", func(s vdaState) bool { return len(s.Errors) == 0 })

	// a dry run proposes the fault and puts nothing on the broker
	before := got.count()
	dry := call("inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1", "dry_run": true})
	if dry["dryRun"] != true || dry["applied"] != false || dry["after"] != "blocked" {
		t.Fatalf("dry run = %+v", dry)
	}
	time.Sleep(time.Second) // a blocked robot would republish within the tick (50 ms)
	if st, _ := got.latest(); got.count() != before || len(st.Errors) != 0 {
		t.Fatalf("the dry run reached the broker: %d states before, %d after, latest %+v", before, got.count(), st)
	}

	// inject for real: the VDA 5050 state shows the blocked robot
	done := call("inject_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1"})
	if done["applied"] != true {
		t.Fatalf("inject = %+v", done)
	}
	got.waitFor(t, "ROBOT_BLOCKED in the VDA 5050 state", func(s vdaState) bool { return s.has("ROBOT_BLOCKED") })
	if st, _ := got.latest(); st.Errors[0].ErrorLevel != "CRITICAL" {
		t.Fatalf("error level = %q, want CRITICAL", st.Errors[0].ErrorLevel)
	}
	faults := call("list_faults", nil)["items"].([]any)
	if len(faults) != 1 || faults[0].(map[string]any)["kind"] != "ROBOT_BLOCKED" {
		t.Fatalf("list_faults = %+v", faults)
	}

	// clear it: the state recovers
	cleared := call("clear_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1"})
	if cleared["applied"] != true || cleared["after"] != "not blocked" {
		t.Fatalf("clear = %+v", cleared)
	}
	got.waitFor(t, "the VDA 5050 state without errors again", func(s vdaState) bool { return len(s.Errors) == 0 })
	if faults := call("list_faults", nil)["items"].([]any); len(faults) != 0 {
		t.Fatalf("list_faults after clear = %+v", faults)
	}
	if robot := call("get_robot", map[string]any{"serialNumber": "R1"}); robot["connected"] != true || len(robot["errors"].([]any)) != 0 {
		t.Fatalf("get_robot after recovery = %+v", robot)
	}
}

// TestAFieldViolationOverMCPShowsInVDA5050SafetyState is the proof amr-fleet-control
// needs (ADR 0009): a ROBOT_FIELD_VIOLATION fault injected over MCP reaches the
// broker as safetyState.fieldViolation true with NO errors[] entry and no emergency
// stop, and clearing it reports false again. Wired as cmd/emulator wires it.
func TestAFieldViolationOverMCPShowsInVDA5050SafetyState(t *testing.T) {
	url := startBroker(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := engine.World{Robots: []engine.RobotSpec{{Manufacturer: "EMU", SerialNumber: "R1", MapID: "S1", Speed: 1, ActionSeconds: 0.1}}}
	clock, robots, systems, nodes, err := w.Build(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.Default()
	px := &proxy{}
	rg, err := mqtt.NewRobotGateway(url, []mqtt.RobotIdentity{{Manufacturer: "EMU", SerialNumber: "R1"}}, px, clock.Now, log)
	if err != nil {
		t.Fatal(err)
	}
	defer rg.Close()
	eng := engine.New(clock, robots, systems, nodes, rg, mqtt.AsrsRouter{})
	eng.Configure(w, 1)
	px.set(eng)

	got := &states{}
	wcs, err := mqtt.Connect(url, "test-wcs-field", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for topic, handle := range map[string]pahomqtt.MessageHandler{
		"vda5050/v3/EMU/R1/state": func(_ pahomqtt.Client, m pahomqtt.Message) {
			var st vdaState
			if json.Unmarshal(m.Payload(), &st) == nil {
				got.mu.Lock()
				got.state = append(got.state, st)
				got.mu.Unlock()
			}
		},
	} {
		if tok := wcs.Subscribe(topic, 1, handle); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
			t.Fatalf("subscribe %s: %v", topic, tok.Error())
		}
	}
	if err := rg.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := eng.Announce(ctx); err != nil {
		t.Fatal(err)
	}
	go func() {
		for ctx.Err() == nil {
			_ = eng.Step(ctx, 100*time.Millisecond)
			time.Sleep(50 * time.Millisecond)
		}
	}()
	srv := httptest.NewServer(newMCPServer(":0", eng, log, "equipment-emulator").Handler)
	defer srv.Close()
	client := sdk.NewClient(&sdk.Implementation{Name: "agent", Version: "0"}, nil)
	session, err := client.Connect(ctx, &sdk.StreamableClientTransport{Endpoint: srv.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatalf("connect MCP: %v", err)
	}
	defer session.Close()
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s %v: err %v, result %+v", name, args, err, res)
		}
		sc, _ := res.StructuredContent.(map[string]any)
		return plainJSON(sc)
	}

	// baseline: the announced state has no error and no field violation
	got.waitFor(t, "the announced state", func(s vdaState) bool { return !s.SafetyState.FieldViolation })

	done := call("inject_fault", map[string]any{"kind": "ROBOT_FIELD_VIOLATION", "target": "R1"})
	if done["applied"] != true {
		t.Fatalf("inject = %+v", done)
	}
	got.waitFor(t, "fieldViolation true in the VDA 5050 state", func(s vdaState) bool { return s.SafetyState.FieldViolation })
	st, _ := got.latest()
	if len(st.Errors) != 0 || st.SafetyState.ActiveEmergencyStop != "NONE" || st.Driving {
		t.Fatalf("the violated state = %+v, want safetyState {NONE, true}, errors [], not driving", st)
	}
	if robot := call("get_robot", map[string]any{"serialNumber": "R1"}); robot["fieldViolation"] != true || len(robot["errors"].([]any)) != 0 {
		t.Fatalf("get_robot while violated = %+v", robot)
	}

	cleared := call("clear_fault", map[string]any{"kind": "ROBOT_FIELD_VIOLATION", "target": "R1"})
	if cleared["applied"] != true {
		t.Fatalf("clear = %+v", cleared)
	}
	got.waitFor(t, "fieldViolation false in the VDA 5050 state", func(s vdaState) bool { return !s.SafetyState.FieldViolation })
	if st, _ := got.latest(); len(st.Errors) != 0 || st.SafetyState.ActiveEmergencyStop != "NONE" {
		t.Fatalf("the recovered state = %+v", st)
	}
	if faults := call("list_faults", nil)["items"].([]any); len(faults) != 0 {
		t.Fatalf("list_faults after clear = %+v", faults)
	}
}

// --- named scenarios and ground truth (EE-F1, EE-F2, ADR 0008) ------------------

// scenarioWorld declares two scenarios on one robot: one blocks it and clears it,
// one blocks it and leaves it blocked.
func scenarioWorld() engine.World {
	at := func(v float64) *float64 { return &v }
	return engine.World{
		Robots: []engine.RobotSpec{{Manufacturer: "EMU", SerialNumber: "R1", MapID: "S1", Speed: 1, ActionSeconds: 0.1}},
		Scenarios: []engine.ScenarioSpec{
			{Name: "block-and-clear", Description: "R1 meets an obstacle for two simulated seconds", Seed: 42, Steps: []engine.ScenarioStepSpec{
				{AtSimSeconds: at(1), Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
				{AtSimSeconds: at(3), Kind: "clear_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
			}},
			{Name: "block-and-stay", Seed: 43, Steps: []engine.ScenarioStepSpec{
				{AtSimSeconds: at(1), Kind: "inject_fault", FaultKind: "ROBOT_BLOCKED", Target: "R1"},
			}},
		},
	}
}

// vdaOrderJSON is a VDA 5050 order the robot drives for a long time (50 m at 1 m/s).
func vdaOrderJSON(orderID string) string {
	return fmt.Sprintf(`{"headerId":1,"timestamp":"2026-12-02T08:00:00.000Z","version":"3.0.0","manufacturer":"EMU","serialNumber":"R1",`+
		`"orderId":%q,"orderUpdateId":0,"nodes":[`+
		`{"nodeId":"a","sequenceId":0,"released":true,"nodePosition":{"x":0,"y":0,"mapId":"S1"},"actions":[]},`+
		`{"nodeId":"b","sequenceId":2,"released":true,"nodePosition":{"x":50,"y":0,"mapId":"S1"},"actions":[]}],`+
		`"edges":[{"edgeId":"e","sequenceId":1,"released":true,"startNodeId":"a","endNodeId":"b","actions":[]}]}`, orderID)
}

func asMaps(v any) []map[string]any {
	raw, _ := v.([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.(map[string]any))
	}
	return out
}

// TestScenarioBlocksARobotAndClearsItAndTheResultAndGroundTruthSayWhatHappened is
// the wave-2 proof of EE-F1 and EE-F2 over a real broker. A WCS sends the robot an
// order over MQTT; an agent runs a named scenario over MCP that blocks the robot
// and clears it; the VDA 5050 state on the broker shows the block and the
// recovery; get_scenario_result reports the order the emulator received, the
// state transitions with simulated timestamps and the time to recovery, with a
// verdict computed from those observations; explain_robot names the injected cause.
func TestScenarioBlocksARobotAndClearsItAndTheResultAndGroundTruthSayWhatHappened(t *testing.T) {
	url := startBroker(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := scenarioWorld()
	clock, robots, systems, nodes, err := w.Build(time.Now())
	if err != nil {
		t.Fatal(err)
	}
	log := slog.Default()
	px := &proxy{}
	rg, err := mqtt.NewRobotGateway(url, []mqtt.RobotIdentity{{Manufacturer: "EMU", SerialNumber: "R1"}}, px, clock.Now, log)
	if err != nil {
		t.Fatal(err)
	}
	defer rg.Close()
	eng := engine.New(clock, robots, systems, nodes, rg, mqtt.AsrsRouter{})
	eng.Configure(w, 1)
	eng.SetScenarioHistory(5)
	px.set(eng)

	// the WCS side: it watches the robot's state and sends it an order
	got := &states{}
	wcs, err := mqtt.Connect(url, "test-wcs", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if tok := wcs.Subscribe("vda5050/v3/EMU/R1/state", 1, func(_ pahomqtt.Client, m pahomqtt.Message) {
		var st vdaState
		if json.Unmarshal(m.Payload(), &st) == nil {
			got.mu.Lock()
			got.state = append(got.state, st)
			got.mu.Unlock()
		}
	}); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("subscribe: %v", tok.Error())
	}
	if err := rg.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if err := eng.Announce(ctx); err != nil {
		t.Fatal(err)
	}
	go func() { // simulated time at wall-clock speed, in 100 ms ticks
		for ctx.Err() == nil {
			_ = eng.Step(ctx, 100*time.Millisecond)
			time.Sleep(100 * time.Millisecond)
		}
	}()

	srv := httptest.NewServer(newMCPServer(":0", eng, log, "equipment-emulator").Handler)
	defer srv.Close()
	session, err := sdk.NewClient(&sdk.Implementation{Name: "agent", Version: "0"}, nil).
		Connect(ctx, &sdk.StreamableClientTransport{Endpoint: srv.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatalf("connect MCP: %v", err)
	}
	defer session.Close()
	call := func(name string, args map[string]any) map[string]any {
		t.Helper()
		res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s %v: err %v, result %+v", name, args, err, res)
		}
		sc, _ := res.StructuredContent.(map[string]any)
		sc = plainJSON(sc) // numbers as float64 (go-sdk 1.9)
		return sc
	}
	waitDone := func(runID string) map[string]any {
		t.Helper()
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if r := call("get_scenario_result", map[string]any{"runId": runID}); r["status"] == "done" {
				return r
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("run %s did not finish: %+v", runID, call("get_scenario_result", map[string]any{"runId": runID}))
		return nil
	}

	got.waitFor(t, "the announced state", func(vdaState) bool { return true })

	// the scenarios are discoverable; a dry run proposes the timeline and changes nothing
	listed := asMaps(call("list_scenarios", nil)["items"])
	if len(listed) != 2 || listed[0]["name"] != "block-and-clear" || listed[0]["seed"] != float64(42) {
		t.Fatalf("list_scenarios = %+v", listed)
	}
	mark := got.count()
	dry := call("run_scenario", map[string]any{"scenario": "block-and-clear", "dry_run": true})
	if dry["applied"] != false || dry["canStart"] != true || len(asMaps(dry["timeline"])) != 2 {
		t.Fatalf("dry run = %+v", dry)
	}
	time.Sleep(2 * time.Second) // a started run would have blocked the robot after one simulated second
	if len(eng.ActiveFaults()) != 0 || got.anyAfter(mark, func(s vdaState) bool { return s.has("ROBOT_BLOCKED") }) >= 0 {
		t.Fatal("the dry run changed the world")
	}

	// run it for real; the WCS sends the robot an order over MQTT while the run is open
	mark = got.count()
	started := call("run_scenario", map[string]any{"scenario": "block-and-clear"})
	runID, _ := started["runId"].(string)
	if started["applied"] != true || runID == "" {
		t.Fatalf("run = %+v", started)
	}
	if tok := wcs.Publish("vda5050/v3/EMU/R1/order", 1, false, vdaOrderJSON("order-1")); !tok.WaitTimeout(10*time.Second) || tok.Error() != nil {
		t.Fatalf("publish order: %v", tok.Error())
	}
	blockedAt := got.waitAnyAfter(t, mark, "ROBOT_BLOCKED in the VDA 5050 state", func(s vdaState) bool { return s.has("ROBOT_BLOCKED") })
	got.waitAnyAfter(t, blockedAt+1, "the state without errors again", func(s vdaState) bool { return len(s.Errors) == 0 })

	res := waitDone(runID)
	if v := res["verdict"].(map[string]any); v["pass"] != true {
		t.Fatalf("verdict = %+v", v)
	}
	orders := asMaps(res["ordersReceived"])
	if len(orders) != 1 || orders[0]["serialNumber"] != "R1" || orders[0]["count"] != float64(1) || orders[0]["accepted"] != float64(1) ||
		asMaps(orders[0]["orders"])[0]["orderId"] != "order-1" {
		t.Fatalf("ordersReceived = %+v", orders)
	}
	var to []string
	for _, tr := range asMaps(res["stateTransitions"]) {
		if tr["id"] != "R1" || tr["subject"] != "robot" {
			t.Fatalf("transition = %+v", tr)
		}
		to = append(to, tr["to"].(string))
	}
	if !contains(to, "ERROR:ROBOT_BLOCKED") || to[len(to)-1] == "ERROR:ROBOT_BLOCKED" {
		t.Fatalf("transitions to %v: the block and the recovery must both show", to)
	}
	faults := asMaps(res["faults"])
	if len(faults) != 1 || faults[0]["effectObserved"] != true || faults[0]["recovered"] != true || faults[0]["cleared"] != true {
		t.Fatalf("faults = %+v", faults)
	}
	if ttr, _ := faults[0]["timeToRecoverySimSeconds"].(float64); ttr < 2 || ttr > 2.5 {
		t.Fatalf("time to recovery = %v simulated seconds, want about 2 (the block lasted from step 1 to step 2)", faults[0]["timeToRecoverySimSeconds"])
	}
	steps := asMaps(res["steps"])
	if len(steps) != 2 || steps[0]["executed"] != true || steps[1]["executed"] != true {
		t.Fatalf("steps = %+v", steps)
	}

	// ground truth after the run: the cause is history, and it names the scenario and its steps
	exp := call("explain_robot", map[string]any{"serialNumber": "R1"})
	c := asMaps(exp["causes"])[0]
	src, cleared := c["source"].(map[string]any), c["clearedBy"].(map[string]any)
	if exp["injected"] != false || c["active"] != false || src["scenario"] != "block-and-clear" || src["runId"] != runID || src["step"] != float64(1) || cleared["step"] != float64(2) {
		t.Fatalf("explain_robot after the run = %+v", exp)
	}

	// a second scenario leaves the robot blocked: explain_robot names the active cause while
	// the broker shows the error
	mark = got.count()
	second := call("run_scenario", map[string]any{"scenario": "block-and-stay"})["runId"].(string)
	waitDone(second)
	got.waitAnyAfter(t, mark, "ROBOT_BLOCKED in the VDA 5050 state", func(s vdaState) bool { return s.has("ROBOT_BLOCKED") })
	exp = call("explain_robot", map[string]any{"serialNumber": "R1"})
	c = asMaps(exp["causes"])[0]
	src = c["source"].(map[string]any)
	if exp["injected"] != true || c["active"] != true || c["fault"].(map[string]any)["kind"] != "ROBOT_BLOCKED" || src["kind"] != "scenario" ||
		src["scenario"] != "block-and-stay" || src["runId"] != second || src["step"] != float64(1) || c["injectedAt"] == "" {
		t.Fatalf("explain_robot while blocked = %+v", exp)
	}
	if recent := asMaps(call("list_scenarios", nil)["recentRuns"]); len(recent) != 2 || recent[0]["runId"] != second || recent[1]["runId"] != runID {
		t.Fatalf("recentRuns = %+v", recent)
	}

	// a person clears it over MCP: the ground truth then says who
	mark = got.count()
	call("clear_fault", map[string]any{"kind": "ROBOT_BLOCKED", "target": "R1"})
	got.waitAnyAfter(t, mark, "the state without errors again", func(s vdaState) bool { return len(s.Errors) == 0 })
	exp = call("explain_robot", map[string]any{"serialNumber": "R1"})
	if by := asMaps(exp["causes"])[0]["clearedBy"].(map[string]any); exp["injected"] != false || by["kind"] != "manual" || by["via"] != "mcp" {
		t.Fatalf("explain_robot after a manual clear = %+v", exp)
	}
}

// anyAfter returns the index of the first state at or after index from that satisfies
// pred, or -1. Waiting only on states that arrived after the stimulus keeps an earlier
// state from satisfying the wait.
func (s *states) anyAfter(from int, pred func(vdaState) bool) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := from; i < len(s.state); i++ {
		if pred(s.state[i]) {
			return i
		}
	}
	return -1
}

func (s *states) waitAnyAfter(t *testing.T, from int, what string, pred func(vdaState) bool) int {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if i := s.anyAfter(from, pred); i >= 0 {
			return i
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s among the %d states published since the stimulus", what, s.count()-from)
	return -1
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
