package mcp

import "context"

// The handlers of the scenario tools and of explain_robot (ADR 0008). They are
// the same use cases the engine offers every adapter; the adapter keeps no
// state of its own: the history of runs, the ground truth and the clock are the
// engine's.

// maxNameLength bounds what is echoed back of a model-supplied name.
const maxNameLength = 64

func (d Deps) listScenarios(ctx context.Context, _ emptyInput) (scenariosOutput, error) {
	scs, err := d.Emulator.Scenarios()
	if err != nil {
		return scenariosOutput{}, mapError(ctx, err)
	}
	return toScenariosOutput(scs, d.Emulator.ScenarioRuns()), nil
}

func (d Deps) runScenario(ctx context.Context, in runScenarioInput) (runPlanView, error) {
	switch {
	case in.Scenario == "":
		return runPlanView{}, toolError(slugBadRequest, "scenario is required: a name from list_scenarios")
	case len(in.Scenario) > maxNameLength:
		return runPlanView{}, toolError(slugScenarioNotFound, "no scenario has a name that long")
	}
	plan, err := d.Emulator.RunScenario(in.Scenario, in.DryRun)
	if err != nil {
		return runPlanView{}, mapError(ctx, err)
	}
	return toRunPlanView(plan, in.DryRun), nil
}

func (d Deps) getScenarioResult(ctx context.Context, in scenarioResultInput) (runResultView, error) {
	if in.RunID == "" {
		return runResultView{}, toolError(slugBadRequest, "runId is required: the id run_scenario answered")
	}
	if len(in.RunID) > maxNameLength {
		return runResultView{}, toolError(slugRunNotFound, "no run has an id that long")
	}
	res, err := d.Emulator.ScenarioResult(in.RunID)
	if err != nil {
		return runResultView{}, mapError(ctx, err)
	}
	return toRunResultView(res), nil
}

func (d Deps) explainRobot(_ context.Context, in robotInput) (explainRobotOutput, error) {
	if _, err := d.robotView(in.SerialNumber); err != nil {
		return explainRobotOutput{}, err
	}
	return toExplainRobotOutput(in.SerialNumber, d.Emulator.Causes(in.SerialNumber)), nil
}
