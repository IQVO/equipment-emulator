// Package mcp is the inbound Model Context Protocol adapter of the equipment
// emulator: a second driving adapter over the SAME application use cases the
// admin REST API calls (internal/application/engine), built on the official MCP
// Go SDK and served over Streamable HTTP only.
//
// Per docs/adr/0007-mcp-surface-for-agents.md the surface is five reads (L1)
// and three writes (L3): list_robots, get_robot, get_asrs, list_faults and
// get_clock; inject_fault, clear_fault and reset_world, each with a dry_run
// argument, reset_world also needing an explicit confirm. ADR 0008 adds named
// fault scenarios and ground truth for diagnosis: list_scenarios,
// get_scenario_result and explain_robot (L1) and run_scenario (L3, dry_run). It never commands a
// robot or a PLC (those speak only MQTT, ADR 0001), never seeds stock, and never
// imports the REST adapter: governance_test.go fails the build on a seam of the
// writes MCP must not offer, and the fitness tests on a forbidden import.
//
// A deliberate deviation from the fleet's separate cmd/mcp binary: all state
// lives in the emulator process's memory, so cmd/emulator serves this handler on
// a second listener (MCP_ADDR). There is no auth of any kind (fleet-wide revert
// 2026-09-11): access control is the in-cluster boundary of a test namespace.
package mcp

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serverName and serverVersion identify this server in the MCP initialize handshake.
const (
	serverName    = "equipment-emulator-mcp"
	serverVersion = "1.0.0"
)

// instructions is what an MCP client is told about this server at initialize.
const instructions = "Equipment emulator of the warehouse: simulated AMR robots (VDA 5050 v3) and AS/RS PLCs, with a simulated clock. " +
	"It is test infrastructure, never real equipment. Read the world with list_robots, get_robot, get_asrs, list_faults and get_clock " +
	"(simulated time and its speed). Change it only with inject_fault, clear_fault and reset_world, which are L3: a human approves before you call. " +
	"Always propose first: pass dry_run=true, which returns exactly what would change (before, after, effects) and changes nothing, then call again " +
	"without it once approved. Fault kinds are ROBOT_BLOCKED, ROBOT_BATTERY (needs value, the state of charge 0-100), ROBOT_DISCONNECT, " +
	"ROBOT_FIELD_VIOLATION (a person in the protective field: the robot stops and reports fieldViolation, no error), ASRS_UNIT (needs aisle) and ASRS_NO_READ (needs port, an output port); an unknown kind is refused. reset_world is destructive: it rebuilds every " +
	"robot and AS/RS from the world file, drops every fault, container and PLC job, and needs confirm=true; simulated time is not reset. " +
	"Named scenarios are seeded fault timelines declared in the world file: list_scenarios shows them, run_scenario (L3, dry_run first) runs one on the simulated clock, one run at a time, " +
	"and get_scenario_result returns what the emulator itself observed (orders received, state transitions, time to recovery, a verdict computed from those observations only). " +
	"explain_robot (and the causes in get_asrs) is ground truth for diagnosis: the injected cause of a state, when and by what. " +
	"This server cannot order a robot, submit a PLC job or seed stock: those go over MQTT and the admin REST API. The robot read model " +
	"resource (warehouse://equipment-emulator/robots/{serialNumber}) loads one robot without a tool call and the run_fault_drill prompt hands you the SOP."

// NewServer builds the MCP server of this service with every tool, resource and
// workflow prompt registered.
func NewServer(deps Deps) *mcp.Server {
	server := mcp.NewServer(
		&mcp.Implementation{Name: serverName, Version: serverVersion},
		&mcp.ServerOptions{Instructions: instructions},
	)
	server.AddReceivingMiddleware(traceToolCalls)
	deps.registerTools(server)
	deps.registerResources(server)
	deps.registerPrompts(server)
	return server
}

// Handler returns the Streamable HTTP handler for the MCP server.
func Handler(server *mcp.Server) http.Handler {
	// Stateless (Agentic Standard v2, AS-4): no Mcp-Session-Id is issued, so the
	// server also answers the 2026-07-28 revision's per-request handshake
	// (server/discover) while legacy initialize clients keep working. Nothing
	// here relies on cross-call session state: the state is the emulator's.
	return mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true},
	)
}
