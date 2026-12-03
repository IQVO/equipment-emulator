package mcp_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	inboundmcp "github.com/IQVO/equipment-emulator/internal/adapters/inbound/mcp"
	"github.com/IQVO/equipment-emulator/internal/application/engine"
	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// recorder is the engine's publisher for tests: it records what reaches the broker.
type recorder struct {
	states      []robot.State
	connections []string
}

func (r *recorder) PublishState(_ context.Context, s robot.State, _ time.Time) error {
	r.states = append(r.states, s)
	return nil
}

func (r *recorder) PublishConnection(_ context.Context, _, serial, st string, _ time.Time) error {
	r.connections = append(r.connections, serial+":"+st)
	return nil
}
func (r *recorder) PublishFactsheet(context.Context, robot.Factsheet, time.Time) error { return nil }
func (r *recorder) PublishEvents(context.Context, string, []asrs.Event, time.Time) error {
	return nil
}

var testWorld = engine.World{
	Robots: []engine.RobotSpec{
		{Manufacturer: "EMU", SerialNumber: "R1", MapID: "S1", Speed: 1, ActionSeconds: 1},
		{Manufacturer: "EMU", SerialNumber: "R2", StartX: 2, MapID: "S1", Speed: 1, ActionSeconds: 1},
	},
	Asrs: []engine.AsrsSpec{{ID: "ASRS1", Aisles: 2, Levels: 2, Slots: 5, BaseSeconds: 1, Ports: []engine.PortSpec{
		{ID: "IN1", Aisle: 1, Kind: "INPUT", NodeID: "in-node"},
		{ID: "OUT1", Aisle: 1, Kind: "OUTPUT", NodeID: "out-node"},
	}}},
}

// harness is a connected in-memory MCP client over the real server wired to the
// real engine, exactly as cmd/emulator wires them (minus MQTT).
type harness struct {
	session *sdk.ClientSession
	eng     *engine.Engine
	rec     *recorder
}

func newHarness(t *testing.T) *harness { return newHarnessWith(t, testWorld) }

// newHarnessWith is newHarness over another world (one that declares scenarios, say).
func newHarnessWith(t *testing.T, w engine.World) *harness {
	t.Helper()
	clock, robots, systems, nodes, err := w.Build(time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	eng := engine.New(clock, robots, systems, nodes, rec, rec)
	eng.Configure(w, 10)
	return &harness{session: connectSession(t, inboundmcp.Deps{Emulator: eng}), eng: eng, rec: rec}
}

func connectSession(t *testing.T, deps inboundmcp.Deps) *sdk.ClientSession {
	t.Helper()
	ctx := context.Background()
	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	serverSession, err := inboundmcp.NewServer(deps).Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })
	client := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

// call invokes a tool and fails the test on a TRANSPORT/protocol error;
// tool-level failures come back as res.IsError.
func call(t *testing.T, session *sdk.ClientSession, name string, args map[string]any) *sdk.CallToolResult {
	t.Helper()
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: transport/protocol error (want a tool result): %v", name, err)
	}
	return res
}

// ok calls a tool, requires success, and returns its structured content.
func (h *harness) ok(t *testing.T, name string, args map[string]any) map[string]any {
	t.Helper()
	res := call(t, h.session, name, args)
	if res.IsError {
		t.Fatalf("%s returned a tool error: %s", name, text(res))
	}
	sc, isMap := res.StructuredContent.(map[string]any)
	if !isMap {
		t.Fatalf("%s: structured content = %#v, want an object", name, res.StructuredContent)
	}
	// go-sdk 1.9 decodes the structured content with json.Number; the tests
	// compare numbers as float64, like any JSON client of the wire format
	out := map[string]any{}
	raw, err := json.Marshal(sc)
	if err != nil {
		t.Fatalf("%s: re-marshal structured content: %v", name, err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: re-decode structured content: %v", name, err)
	}
	return out
}

// failWith calls a tool and requires an isError result whose text starts with the slug want.
func failWith(t *testing.T, session *sdk.ClientSession, name string, args map[string]any, want string) {
	t.Helper()
	res := call(t, session, name, args)
	if !res.IsError {
		t.Fatalf("%s: expected an isError tool result, got %#v", name, res.StructuredContent)
	}
	if got := text(res); !strings.HasPrefix(got, want+": ") {
		t.Fatalf("%s: error text %q does not start with %q", name, got, want+": ")
	}
}

func text(res *sdk.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, isText := c.(*sdk.TextContent); isText {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func items(t *testing.T, m map[string]any) []map[string]any {
	t.Helper()
	raw, _ := m["items"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		out = append(out, r.(map[string]any))
	}
	return out
}
