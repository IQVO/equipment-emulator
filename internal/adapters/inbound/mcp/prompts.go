package mcp

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// runFaultDrillSOP is the operator standard-operating-procedure the
// run_fault_drill prompt hands to the model (Agentic Standard v2, AS-3). Prompts
// encode how to interpret results, when to ask a human and what "done" means;
// this one names tools but NEVER calls them.
const runFaultDrillSOP = `You are running a fault drill on the simulated equipment of the warehouse emulator: inject one fault, watch what the control side does, clear it, confirm recovery. This is test infrastructure, never real equipment. Use only the MCP tools of equipment-emulator; never assume state, read it.

Procedure:
1. get_robot(serialNumber = "{{SERIAL}}") and get_clock: note the state, the errors it reports and the simulated time (the speed says how fast simulated time runs against your wall clock). list_faults: confirm nothing else is active, so what you observe is yours.
2. Propose: inject_fault(kind, target = "{{SERIAL}}", dry_run = true). Show the human the before, after and effects it returns. The fault kinds are ROBOT_BLOCKED, ROBOT_BATTERY (with value), ROBOT_DISCONNECT, ROBOT_FIELD_VIOLATION (a person in the protective field), ASRS_UNIT (with aisle) and ASRS_NO_READ (with port); an unknown kind is refused.
3. inject_fault is L3: wait for the human's approval, then call it again WITHOUT dry_run. Do not infer approval.
4. Observe: get_robot again. A blocked robot reports a CRITICAL ROBOT_BLOCKED error; a field-violated one shows fieldViolation=true and NO error (a control system that reads only errors never sees it); a disconnected one shows connected=false and publishes nothing until cleared; list_faults names the injected cause.
5. Recover: clear_fault(kind, target = "{{SERIAL}}", dry_run = true) first, then, once approved, without dry_run. Confirm with get_robot that the error left its state (or fieldViolation is false again) and list_faults is empty again.

To run a named scenario instead of one fault: list_scenarios, then run_scenario(scenario, dry_run = true) and show the human the timeline, then run_scenario without dry_run once approved (one run at a time), then get_scenario_result(runId) until the status is done. The verdict is the emulator's own: it says what it observed, not what the systems under test intended. explain_robot("{{SERIAL}}") names the injected cause of a robot's state (and get_asrs the causes on an AS/RS) when you need to check a diagnosis against the ground truth.

Rules:
- reset_world is destructive (every fault, container and PLC job is discarded and every robot restarts): offer it only when the human asks for a clean world, show dry_run=true first, and call it with confirm=true only after explicit approval.
- Nothing here can order a robot, submit a PLC job or seed stock: those are MQTT and REST operations of the systems under test. Do not promise them.
- An unknown robot or AS/RS id is a not-found answer, not a fault.

Done means: the fault was injected with approval, you observed its effect in the robot's or AS/RS's state, you cleared it with approval, and get_robot and list_faults show the world as you found it.`

// registerPrompts adds the workflow prompt (the operator SOP of this service).
// Read-only by construction: a prompt returns text.
func (d Deps) registerPrompts(server *mcp.Server) {
	server.AddPrompt(&mcp.Prompt{
		Name:        "run_fault_drill",
		Description: "Standard operating procedure for a fault drill on a simulated robot: read its state, propose a fault with dry_run, inject it on human approval, observe, clear it on approval and confirm recovery.",
		Arguments: []*mcp.PromptArgument{{
			Name:        "serialNumber",
			Description: "the serial number of the robot to run the drill on, e.g. R1",
			Required:    true,
		}},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		serial := strings.TrimSpace(req.Params.Arguments["serialNumber"])
		if serial == "" {
			serial = "<serialNumber>"
		}
		return &mcp.GetPromptResult{
			Description: "How to run a fault drill: read, propose with dry_run, inject on approval, observe, clear on approval, confirm recovery.",
			Messages: []*mcp.PromptMessage{{
				Role:    "user",
				Content: &mcp.TextContent{Text: strings.ReplaceAll(runFaultDrillSOP, "{{SERIAL}}", serial)},
			}},
		}, nil
	})
}
