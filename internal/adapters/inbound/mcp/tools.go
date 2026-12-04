package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/IQVO/equipment-emulator/internal/application/engine"
	"github.com/IQVO/equipment-emulator/internal/domain/asrs"
	"github.com/IQVO/equipment-emulator/internal/domain/robot"
)

// Emulator is the slice of the application layer this adapter uses: the reads
// the admin REST API serves (robots, an AS/RS) plus the fault and reset use
// cases, plus the named scenario runs and the ground truth of diagnosis (Scenarios,
// RunScenario, ScenarioResult, ScenarioRuns, Causes: ADR 0008). *engine.Engine implements it. It deliberately lacks HandleOrder,
// HandleInstantActions, SubmitJob, CancelJob, Seed, PlaceAtPort and Step: an
// agent never commands a robot or a PLC, never seeds stock and never drives the
// clock (docs/adr/0007; governance_test.go).
type Emulator interface {
	Robots() []robot.State
	IsDisconnected(serial string) bool
	Asrs(id string) (asrs.View, bool)
	ActiveFaults() []engine.Fault
	Clock() engine.ClockView
	ApplyFault(ctx context.Context, f engine.Fault, dryRun bool) (engine.FaultChange, error)
	ResetWorld(ctx context.Context, dryRun bool) (engine.ResetPlan, error)
	Scenarios() ([]engine.Scenario, error)
	RunScenario(name string, dryRun bool) (engine.RunPlan, error)
	ScenarioResult(id string) (engine.RunResult, error)
	ScenarioRuns() []engine.RunSummary
	Causes(target string) []engine.Cause
}

// Deps is everything the MCP tools need, injected by the composition root.
type Deps struct {
	Emulator Emulator
}

// --- inputs -------------------------------------------------------------------

type emptyInput struct{}

type robotInput struct {
	SerialNumber string `json:"serialNumber" jsonschema:"the robot serial number from the world file, e.g. R1"`
}

type asrsInput struct {
	AsrsID string `json:"asrsId" jsonschema:"the AS/RS id from the world file, e.g. ASRS1"`
}

// injectFaultInput mirrors the admin API's POST /faults body, with the fields a
// kind does not use left out and dry_run added.
type injectFaultInput struct {
	Kind   string   `json:"kind" jsonschema:"the fault kind: ROBOT_BLOCKED, ROBOT_BATTERY, ROBOT_DISCONNECT, ROBOT_FIELD_VIOLATION, ASRS_UNIT or ASRS_NO_READ; anything else is refused"`
	Target string   `json:"target" jsonschema:"the robot serial number (ROBOT_*) or the AS/RS id (ASRS_*)"`
	Aisle  int      `json:"aisle,omitempty" jsonschema:"optional for most kinds, required for ASRS_UNIT: the 1-based aisle whose unit is held"`
	Port   string   `json:"port,omitempty" jsonschema:"optional for most kinds, required for ASRS_NO_READ: the output port that reads no container id"`
	Value  *float64 `json:"value,omitempty" jsonschema:"optional for most kinds, required for ROBOT_BATTERY: the state of charge in percent, 0 to 100"`
	DryRun bool     `json:"dry_run,omitempty" jsonschema:"optional; true returns exactly what would change and changes nothing; omitted or false applies the change"`
}

type clearFaultInput struct {
	Kind   string `json:"kind" jsonschema:"the fault kind to clear: ROBOT_BLOCKED, ROBOT_BATTERY, ROBOT_DISCONNECT, ROBOT_FIELD_VIOLATION, ASRS_UNIT or ASRS_NO_READ"`
	Target string `json:"target" jsonschema:"the robot serial number (ROBOT_*) or the AS/RS id (ASRS_*)"`
	Aisle  int    `json:"aisle,omitempty" jsonschema:"optional for most kinds, required for ASRS_UNIT: the 1-based aisle whose unit is released"`
	Port   string `json:"port,omitempty" jsonschema:"optional for most kinds, required for ASRS_NO_READ: the output port that reads again"`
	DryRun bool   `json:"dry_run,omitempty" jsonschema:"optional; true returns exactly what would change and changes nothing; omitted or false applies the change"`
}

type runScenarioInput struct {
	Scenario string `json:"scenario" jsonschema:"the scenario name from list_scenarios, e.g. block-and-clear-r1"`
	DryRun   bool   `json:"dry_run,omitempty" jsonschema:"optional; true returns the exact timeline the run would execute and changes nothing; omitted or false starts the run"`
}

type scenarioResultInput struct {
	RunID string `json:"runId" jsonschema:"the run id run_scenario answered, e.g. run-1; list_scenarios names the recent ones"`
}

type resetWorldInput struct {
	Confirm bool `json:"confirm,omitempty" jsonschema:"optional for a dry run, required as true to apply: the explicit confirmation of a destructive reset"`
	DryRun  bool `json:"dry_run,omitempty" jsonschema:"optional; true returns what the reset would discard and changes nothing"`
}

// --- outputs ------------------------------------------------------------------

type robotsOutput struct {
	Items []robotView `json:"items"`
}

type faultsOutput struct {
	Items []faultView `json:"items"`
}

// --- registry -----------------------------------------------------------------

// registerTools adds the twelve tools. The annotation literal is inlined per
// tool so the fleet's static authority sensor can prove ReadOnlyHint: the five
// reads are annotated read-only, idempotent and closed-world and declare L1; the
// three writes are not read-only, closed-world (the simulated world is the
// emulator's own) and declare L3 (Agentic Standard v2, ADR 0007). TestToolSurface
// pins the set; reset_world alone is annotated destructive.
func (d Deps) registerTools(server *mcp.Server) {
	d.registerReads(server)
	d.registerScenarioTools(server)
	d.registerWrites(server)
}

// registerReads adds the five reads of ADR 0007.
func (d Deps) registerReads(server *mcp.Server) {
	closedWorld := false

	addTool(server, &mcp.Tool{
		Name: "list_robots",
		Description: "List every simulated robot, sorted by serial number: manufacturer, whether it is connected (false while a ROBOT_DISCONNECT fault holds it off the broker), " +
			"its order, last node, position, battery, load, whether its protective field is violated (fieldViolation, true while a ROBOT_FIELD_VIOLATION fault holds it; never an error), " +
			"the errors it reports in its VDA 5050 state and the faults injected on it. " +
			"Read-only, the same data as the admin API's GET /robots.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listRobots)

	addTool(server, &mcp.Tool{
		Name: "get_robot",
		Description: "Read one simulated robot by serial number (the same fields as one list_robots item). Read-only; " +
			"an unknown serial number fails with robot-not-found.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getRobot)

	addTool(server, &mcp.Tool{
		Name: "get_asrs",
		Description: "Read one simulated AS/RS: the container in each occupied rack slot and port, each aisle unit's state (IDLE, EXECUTE or HELD), its current job and queue, " +
			"and the faults injected on it. Read-only, the same data as the admin API's GET /asrs/{asrsId}; an unknown id fails with asrs-not-found.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getAsrs)

	addTool(server, &mcp.Tool{
		Name: "list_faults",
		Description: "List the faults that are switched on now (kind, target, aisle, port, value), sorted by kind then target. " +
			"This is the injected cause behind what list_robots and get_asrs show. Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listFaults)

	addTool(server, &mcp.Tool{
		Name: "get_clock",
		Description: "Read the simulated clock: the simulated time every published VDA 5050 and AS/RS message carries, and its speed " +
			"(simulated seconds per wall-clock second, SIM_SPEED). Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getClock)
}

// registerScenarioTools adds the named scenarios and the ground truth of diagnosis (ADR 0008):
// three reads and the L3 run_scenario.
func (d Deps) registerScenarioTools(server *mcp.Server) {
	closedWorld := false
	notDestructive := false

	addTool(server, &mcp.Tool{
		Name: "explain_robot",
		Description: "Ground truth for diagnosis: the injected cause currently or last affecting one robot's state, from the emulator's own record. For each fault: its kind, the simulated time it was injected, its source (a manual injection, via the admin API or MCP, or a scenario name, run and step), whether it is still active (or when and by what it was cleared) and the get_robot fields it explains. " +
			"Use it to score a diagnosis of why the robot is stopped. A robot nothing was injected on answers an empty list: its state is its own. Read-only; an unknown serial number fails with robot-not-found. For an AS/RS the same causes are on get_asrs.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.explainRobot)

	addTool(server, &mcp.Tool{
		Name: "list_scenarios",
		Description: "List the named fault scenarios the world file declares: each a seeded timeline of steps (simulated seconds after the start, inject_fault or clear_fault, the fault) that run_scenario executes on the simulated clock, plus the recent runs (run id, scenario, status) whose results get_scenario_result returns. " +
			"Read-only.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.listScenarios)

	addTool(server, &mcp.Tool{
		Name: "get_scenario_result",
		Description: "Read the result of a scenario run: its status (pending, running or done), the steps executed with their simulated times and what the emulator itself observed: the VDA 5050 orders it received per robot, the state transitions of robots and AS/RS units with simulated timestamps, " +
			"and for each injected fault when its effect showed, when it was cleared and the time to recovery in simulated seconds. When done, the verdict (pass, and the reasons it failed) is computed from those observations only, never from a sibling. Read-only; an unknown or evicted run id fails with scenario-run-not-found.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL1),
	}, d.getScenarioResult)

	addTool(server, &mcp.Tool{
		Name: "run_scenario",
		Description: "L3, changes the simulated world on human approval: start a named fault scenario (list_scenarios). Its steps inject and clear faults at their simulated times, driven by the simulated clock, so the same scenario with the same tick gives the same result; read the outcome with get_scenario_result using the run id returned. " +
			"One run at a time: a second call fails with scenario-already-running naming the run in the way. Pass dry_run=true first: it returns the exact timeline the run would execute (each step with the simulated time it would fire at) and changes nothing. " +
			"An unknown name fails with scenario-not-found. reset_world drops the runs and ends a running one.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &notDestructive, IdempotentHint: false, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL3),
	}, d.runScenario)
}

// registerWrites adds the three L3 writes of ADR 0007.
func (d Deps) registerWrites(server *mcp.Server) {
	closedWorld := false
	destructive := true
	notDestructive := false

	addTool(server, &mcp.Tool{
		Name: "inject_fault",
		Description: "L3, changes the simulated world on human approval: switch a fault on (ROBOT_BLOCKED stops a robot with a CRITICAL error, ROBOT_FIELD_VIOLATION stops a robot in its protective field and reports safetyState.fieldViolation with no error, " +
			"ROBOT_BATTERY forces the state of charge, ROBOT_DISCONNECT silences a robot and drops its commands, ASRS_UNIT holds an aisle unit, ASRS_NO_READ makes an output port report arrivals without a container id). " +
			"Pass dry_run=true first: it returns exactly what would change (before, after, effects) and changes nothing. Repeating a call converges. " +
			"An unknown kind fails with unknown-fault-kind, an unknown robot or AS/RS with robot-not-found or asrs-not-found.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &notDestructive, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL3),
	}, d.injectFault)

	addTool(server, &mcp.Tool{
		Name: "clear_fault",
		Description: "L3, changes the simulated world on human approval: switch a fault off (a blocked or field-violated robot resumes its order, a disconnected robot publishes ONLINE and its state again, a held unit resumes). " +
			"Pass dry_run=true first for exactly what would change. Clearing a clear fault changes nothing. Clearing ROBOT_BATTERY drops the fault record only: " +
			"the state of charge stays where it is.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &notDestructive, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL3),
	}, d.clearFault)

	addTool(server, &mcp.Tool{
		Name: "reset_world",
		Description: "L3 and DESTRUCTIVE, on human approval: rebuild every robot and AS/RS from the world file, dropping every fault, every container in a rack or on a port " +
			"and every PLC job; the robots announce themselves again. Simulated time is not reset. Applying needs confirm=true; dry_run=true reports what would be discarded " +
			"without it and changes nothing.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: false, DestructiveHint: &destructive, IdempotentHint: true, OpenWorldHint: &closedWorld},
		Meta:        authorityMeta(authorityL3),
	}, d.resetWorld)
}

// addTool registers one tool. A handler error is returned to the SDK as the
// handler's error, which the SDK turns into an isError tool result (never a
// transport/protocol failure), carrying the error text.
func addTool[In, Out any](
	server *mcp.Server,
	tool *mcp.Tool,
	handle func(context.Context, In) (Out, error),
) {
	mcp.AddTool(server, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		out, err := handle(ctx, in)
		if err != nil {
			var zero Out
			return nil, zero, err
		}
		return nil, out, nil
	})
}

// --- reads --------------------------------------------------------------------

func (d Deps) listRobots(_ context.Context, _ emptyInput) (robotsOutput, error) {
	faults := d.Emulator.ActiveFaults()
	out := robotsOutput{Items: []robotView{}}
	for _, s := range d.Emulator.Robots() {
		out.Items = append(out.Items, toRobotView(s, !d.Emulator.IsDisconnected(s.SerialNumber), faults))
	}
	return out, nil
}

func (d Deps) getRobot(_ context.Context, in robotInput) (robotView, error) {
	return d.robotView(in.SerialNumber)
}

// robotView is the one read model of a robot: the tool and the resource both use it.
func (d Deps) robotView(serial string) (robotView, error) {
	for _, s := range d.Emulator.Robots() {
		if s.SerialNumber == serial {
			return toRobotView(s, !d.Emulator.IsDisconnected(serial), d.Emulator.ActiveFaults()), nil
		}
	}
	return robotView{}, toolError("robot-not-found", "unknown robot: "+logReplacer.Replace(serial))
}

func (d Deps) getAsrs(_ context.Context, in asrsInput) (asrsView, error) {
	v, ok := d.Emulator.Asrs(in.AsrsID)
	if !ok {
		return asrsView{}, toolError("asrs-not-found", "unknown asrs: "+logReplacer.Replace(in.AsrsID))
	}
	return toAsrsView(v, d.Emulator.ActiveFaults(), d.Emulator.Causes(in.AsrsID)), nil
}

func (d Deps) listFaults(_ context.Context, _ emptyInput) (faultsOutput, error) {
	return faultsOutput{Items: toFaultViews(d.Emulator.ActiveFaults(), func(engine.Fault) bool { return true })}, nil
}

func (d Deps) getClock(_ context.Context, _ emptyInput) (clockView, error) {
	return toClockView(d.Emulator.Clock()), nil
}

// --- writes -------------------------------------------------------------------

func (d Deps) injectFault(ctx context.Context, in injectFaultInput) (faultChangeView, error) {
	f := engine.Fault{Kind: engine.FaultKind(in.Kind), Target: in.Target, Aisle: in.Aisle, Port: in.Port, Active: true}
	if in.Value != nil {
		f.Value = *in.Value
	}
	if err := validateFault(f, in.Value != nil); err != nil {
		return faultChangeView{}, err
	}
	return d.change(ctx, f, in.DryRun)
}

func (d Deps) clearFault(ctx context.Context, in clearFaultInput) (faultChangeView, error) {
	f := engine.Fault{Kind: engine.FaultKind(in.Kind), Target: in.Target, Aisle: in.Aisle, Port: in.Port}
	if err := validateFault(f, false); err != nil {
		return faultChangeView{}, err
	}
	return d.change(ctx, f, in.DryRun)
}

// validateFault refuses a call that lacks what its kind needs, in tool
// vocabulary. It leaves unknown kinds, unknown ids and bad aisles or ports to the
// use case, which refuses them exactly as POST /faults does.
func validateFault(f engine.Fault, hasValue bool) error {
	if f.Target == "" {
		return toolError(slugBadRequest, "target is required")
	}
	switch f.Kind {
	case engine.FaultAsrsUnit:
		if f.Aisle < 1 {
			return toolError(slugBadRequest, "aisle (1-based) is required for ASRS_UNIT")
		}
	case engine.FaultAsrsNoRead:
		if f.Port == "" {
			return toolError(slugBadRequest, "port (an output port) is required for ASRS_NO_READ")
		}
	case engine.FaultRobotBattery:
		if f.Active && !hasValue {
			return toolError(slugBadRequest, "value (the state of charge, 0 to 100) is required to inject ROBOT_BATTERY")
		}
		if f.Active && (f.Value < 0 || f.Value > 100) {
			return toolError(slugBadRequest, "value must be a state of charge between 0 and 100")
		}
	}
	return nil
}

// change runs the fault use case. A change that was applied but whose publish to
// the broker failed is command-not-applied, as on REST.
func (d Deps) change(ctx context.Context, f engine.Fault, dryRun bool) (faultChangeView, error) {
	ch, err := d.Emulator.ApplyFault(ctx, f, dryRun)
	if err != nil {
		if ch.Applied {
			return faultChangeView{}, notApplied(ctx, err)
		}
		return faultChangeView{}, mapError(ctx, err)
	}
	return toFaultChangeView(ch, dryRun), nil
}

func (d Deps) resetWorld(ctx context.Context, in resetWorldInput) (resetView, error) {
	if !in.DryRun && !in.Confirm {
		return resetView{}, toolError(slugConfirmationRequired,
			"reset_world discards every fault, container and PLC job; call it with confirm=true to apply, or dry_run=true to see what it would discard")
	}
	plan, err := d.Emulator.ResetWorld(ctx, in.DryRun)
	if err != nil {
		if plan.Applied {
			return resetView{}, notApplied(ctx, err)
		}
		return resetView{}, mapError(ctx, err)
	}
	return toResetView(plan, in.DryRun), nil
}
