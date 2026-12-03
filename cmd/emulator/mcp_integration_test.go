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
