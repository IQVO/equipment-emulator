# ADR 0008: Named fault scenarios with results, and ground truth for diagnosis

- Status: Accepted (2026-12-02). Extends [ADR 0007](/docs/adr/0007-mcp-surface-for-agents) (the MCP surface, its
  tool budget and its error slugs); builds on [ADR 0004](/docs/adr/0004-simulated-time-fault-injection-and-admin-api)
  (simulated time and faults) and records the REST decision against
  [ADR 0006](/docs/adr/0006-rest-guideline-on-the-admin-api). Plan: warehouse-systems
  `.hermes/plans/2026-12-02_073500-agentic-gap-mcp-agents.md` section 4.6 (items EE-F1 and EE-F2); wave-2 addendum of
  the pinned contracts.

## Context

ADR 0007 let an agent switch one fault on and off. Two things were missing for the emulator to be the ground-truth
world the control agents (`amr-fleet-control`, `asrs-control`, `warehouse-ops-agent`) are tested against:

1. **A repeatable drill.** A fault drill that is a person's sequence of `inject_fault` and `clear_fault` calls cannot be
   repeated, compared or scored. The same timeline has to be a named thing, driven by the simulated clock so it does
   not depend on how fast an agent calls tools, with a result that says what happened.
2. **The answer key.** A diagnosis agent that says "R1 is stopped because of an obstacle" can only be scored if
   something knows why R1 is stopped. The emulator does: it put the fault there.

Rule 8 of this repository stands: no database. Whatever is kept is kept in memory, bounded, and is lost on restart.

## Decision

### Scenarios (EE-F1)

1. **A scenario is declared in the world file.** `config/world.example.yaml` gains a `scenarios:` list. Each scenario has
   a `name` (1 to 64 lowercase letters, digits and hyphens), an optional `description`, an optional integer `seed`, an
   optional `settleSeconds` (default 30, at most 3600) and 1 to 100 `steps`. A step is
   `{atSimSeconds, kind, faultKind, target, aisle, port, value}`: `atSimSeconds` is relative to the start of the run
   (0 to 86400, in time order), `kind` is `inject_fault` or `clear_fault`, and `faultKind`, `target` and the parameters
   are those of `POST /faults`. At most 50 scenarios.
2. **Validated at load, refused at boot.** `config.Load` and `World.Build` (so also `reset_world`) call
   `World.CompileScenarios`, which refuses an unknown step kind, an unknown fault kind, a target that is not a robot
   (for `ROBOT_*`) or an AS/RS (for `ASRS_*`) of the world, an aisle outside the AS/RS, a no-read port that is not an
   `OUTPUT` port of it, a missing or out-of-range battery `value`, a parameter the fault kind does not take, a missing
   `atSimSeconds`, steps out of time order, a duplicate or malformed name. The error names the scenario and the step
   (`scenario "x" step 2: ...`) and the process exits non-zero, like any bad world file.
3. **The seed is provenance, not randomness.** The timeline is explicit, so nothing in a run is random. The `seed` is
   echoed by `list_scenarios`, the run plan and the result, so a result can be tied to the scenario that produced it;
   two runs of one scenario with the same tick give the same result, and a test pins that. A future randomised step
   (jitter) would draw from this seed.
4. **A run is driven by the simulated clock only.** `run_scenario` records the run at the current simulated time (a
   tick boundary: the clock moves only in `Step`). `Step` advances the clock, fires every step that is due (the first
   tick at or after `start + atSimSeconds`), then ticks the robots and the AS/RS, then observes the world. Steps fire
   **before** the robots tick, so a fault shows in the state of the very tick it was injected on. A run is
   `pending` until the first tick sees it, `running` while it fires and watches, and `done` once every step has run and
   every fault it watches is settled (see below) or `settleSeconds` have passed since the last step. **One run at a
   time:** a second `run_scenario` is refused with `scenario-already-running` naming the run in the way. There is no
   hidden state: the run, its history and the clock are the engine's, and the adapter keeps none.
5. **The steps run the same use cases as the fault tools.** A step is validated and committed by the code behind
   `inject_fault` and `clear_fault` (`previewLocked`, `commitLocked`), so a scenario can do nothing a person could not do
   over MCP. As there, clearing `ROBOT_BATTERY` drops the record and leaves the charge alone.

### What the emulator observed

6. **Results come from the emulator's own observations; no sibling is asked.** While a run is open the engine records:
   - **Orders received per robot:** every VDA 5050 order that reaches `HandleOrder` (the MQTT gateway calls it), with
     the simulated time, the order id and update id, `accepted` or `rejected` and the reason (the robot's own VDA 5050
     error type, or `ROBOT_DISCONNECTED` for an order sent to a fault-disconnected robot). Every robot of the world is
     listed, so "zero orders" is explicit.
   - **State transitions of robots and AS/RS units** with simulated timestamps: a robot is `DISCONNECTED`,
     `ERROR:<types>`, `CHARGING`, `DRIVING`, `WORKING` (not driving, released nodes left) or `IDLE`; an AS/RS unit is
     `IDLE`, `EXECUTE` or `HELD`. A transition is recorded when the label changes after a tick. The first
     `from` of a subject is its state when the run was requested.
   - **For each fault the scenario injected:** when its effect first showed, when it was cleared and by what, when the
     world was seen to have recovered, the **time to recovery** (injection to recovery, in simulated seconds: the outage
     the emulator saw) and the **recovery lag** (clear to recovery).
   - **Interventions:** a manual change of a fault while the run was open. The run goes on; the result says it was not
     the scenario's alone.
7. **Effect and recovery per fault kind**, read every tick from the emulator's own state:

   | Kind | Effect shows when | Recovered when |
   | --- | --- | --- |
   | `ROBOT_BLOCKED` | the robot reports `ROBOT_BLOCKED` | cleared, the error gone and, if the robot was driving when it was blocked, driving again (or nothing released left to do) |
   | `ROBOT_DISCONNECT` | the robot is fault-disconnected | cleared and connected again |
   | `ROBOT_BATTERY` | the state of charge is at or below the forced `value` | the state of charge is above `value` again: only the system under test can do that (a `startCharging` action over MQTT), clearing the record does not |
   | `ASRS_UNIT` | the unit of the aisle is `HELD` | cleared and the unit is not `HELD` |
   | `ASRS_NO_READ` | an arrival at the port reports no container id: **needs traffic**, so it is not required | cleared (the port reads again) |

8. **The verdict is computed from those observations only.** It passes when every step ran without error, every
   fault whose effect can be read was seen to take effect, and every fault the scenario cleared was seen to recover
   within the run; otherwise `pass` is false and `reasons` say which (`ROBOT_BATTERY on R2 did not recover within the run`).
   A fault the scenario never clears is reported, not judged. The verdict says what the emulator saw, never what a
   sibling intended; a scenario has no assertions about the systems under test beyond what these observations show, and
   the orders received are data for the caller to judge.

### History

9. **In memory, bounded, reset by `reset_world`.** The engine keeps the newest `SCENARIO_HISTORY` runs (default **20**,
   1 to 1000; the chart value is `config.scenarioHistory`); the oldest leaves first and the running one never does. A
   result that left the history is `scenario-run-not-found`. Each list of observations of one run is cut at 500 entries
   and the result says `truncated`. `reset_world` drops every run and ends the running one (its plan and result say how
   many: `scenarioRunsDiscarded`, `scenarioRunAborted`); run ids (`run-1`, `run-2`, ...) are never reused. Nothing
   survives a restart.

### Tools (all MCP, all on `MCP_ADDR`)

10. **Four tools; the budget goes from eight to twelve.** `maxTools` in `governance_test.go` is raised by this ADR, as
    ADR 0007 said such a change must be.

    | Tool | Level | What it does |
    | --- | --- | --- |
    | `list_scenarios` | L1 | the scenarios (name, description, seed, steps) and the recent runs (id, scenario, status) |
    | `run_scenario` | L3 | `scenario`, `dry_run`; dry run returns the exact timeline it would execute (each step with the simulated time it would fire at, `canStart`, the run in the way) and changes nothing; the real call returns the same fields plus `runId` |
    | `get_scenario_result` | L1 | `runId`; status `pending`, `running` or `done`, the steps with their simulated times, the orders received per robot, the state transitions, the faults with their times and time to recovery, the interventions and, when done, the verdict |
    | `explain_robot` | L1 | `serialNumber`; the ground truth below |

    New slugs, carried in the tool text `<slug>: <detail>` like the others: `scenario-not-found`,
    `scenario-run-not-found`, `scenario-already-running`. The prompt `run_fault_drill` gains a paragraph on scenarios.

### Ground truth (EE-F2)

11. **The engine keeps a cause for every fault.** The latest injection of each fault (kind, target, aisle, port) is a
    `Cause`: the fault, the simulated time it was injected, its **source** and, once cleared, when and by what. The source
    is `manual` with `via` `admin-api` (`POST /faults`) or `mcp` (`inject_fault`), or `scenario` with the scenario name,
    run id and step. A repeated injection of an active fault keeps the original cause; a new injection replaces the
    previous one of the same fault, so the list is bounded by what the world can hold; a dry run records nothing;
    `reset_world` forgets them all. `POST /faults` now feeds the causes as well as the fault list, so the ground truth is
    true whichever surface injected.
12. **`explain_robot` (L1).** For a robot: `injected` (an injected fault acts on it now), the `causes` (active first, then the
    most recently injected) each with the fault, `active`, `injectedAt`, `source`, `clearedAt` and `clearedBy`, and
    `explains`, the fields of the `get_robot` read model the fault accounts for (`errors[ROBOT_BLOCKED]` and `driving`;
    `stateOfCharge`, plus `errors[BATTERY_EMPTY]` at 0; `connected`), and a one-sentence `summary`. A robot nothing was injected on answers an
    empty list and says its state is its own: that too is ground truth. An unknown serial is `robot-not-found`.
13. **The AS/RS model supports it, so `get_asrs` carries the same causes** (a `causes` list of the same shape;
    `explains` is `units[A<n>].state` for `ASRS_UNIT` and the port's arrival telegrams for `ASRS_NO_READ`), instead of a
    fifth tool. This is an additive field of the `get_asrs` output.

### REST parity: none

14. **No REST endpoints for scenarios, results or causes.** `.claude/rules/rest-api.md` and ADR 0006 require nothing
    like MCP/REST parity: ADR 0006 applies the fleet REST guideline to the routes that exist, and ADR 0007 already
    has an MCP tool with no REST equivalent (`reset_world`). The fleet rule that an agent surface never offers a write
    "the REST and domain layers do not already guard" is met: a scenario step is `inject_fault` or `clear_fault`, which
    `POST /faults` already offers, through the same validation. Adding REST would mean four routes, an `Idempotency-Key`
    on the POST, paging, a new problem catalogue and OpenAPI changes that `spec-breaking` and `docs-api-drift` gate, for
    a consumer that does not exist (`asrs-control`'s e2e test uses `POST /faults` and `POST /asrs/{id}/...` and nothing
    else). If a non-MCP caller needs scenarios, that is a new ADR.

### Configuration and packaging

15. `SCENARIO_HISTORY` (default 20) is read by `internal/config`; the chart renders it (`config.scenarioHistory`) and
    ships the example scenarios in its `world:` value; the chart test and the all-components values cover it.

### One sensor changed

16. `governance_test.go` forbids the MCP adapter from using the engine's `Seed` and `Step` seams (an agent never seeds
    stock or drives the clock). It matched any identifier of that name, which a scenario's `seed` and a step's number
    now are. It now matches a **call** (`Seed(`, `Step(`); a method value needs the method in the `Emulator` interface,
    which `TestOnlyTheFaultResetScenarioAndGroundTruthUseCasesAreInTheEmulatorSeam` pins by name. The sensor's own test
    has bite fixtures for both directions.

## Consequences

- An agent can run the plan's fault drill without a person at a prompt: dry run, approval, run, read the result, and
  score a diagnosis against `explain_robot`. `cmd/emulator/mcp_integration_test.go` does it against a Mosquitto
  testcontainer: an order sent over MQTT, a scenario that blocks the robot and clears it, the block and the recovery in
  the VDA 5050 state on the broker, the order, the transitions and the recovery time in the result, and the injected
  cause (scenario, run, step) from `explain_robot`.
- Timestamps are simulated and tick-granular: a step fires on the first tick at or after its time, so at a 100 ms tick
  a recovery time is exact to 0.1 s. A test that compares them must use the tick it ran with.
- A scenario that needs the control side to react (a flat battery that must be recharged) fails its verdict if the
  control side does not, which is the point; one that needs traffic to show its effect (`ASRS_NO_READ`) reports the
  effect only when a container arrives and does not fail without it.
- The emulator holds up to 20 runs of at most a few hundred observations in memory; a larger history is a deliberate
  setting. Editing a scenario means editing the world file and restarting, like any world change.
- Not here, on purpose: assertions about the systems under test in the world file (the verdict is generic), randomised
  or generated timelines, persisted history, a scenario that commands a robot or a PLC (ADR 0007 still forbids it), and
  A2A.
- Guides: `CLAUDE.md` (the ADR range `0001-0004` and the list of what the MCP listener adds), `.claude/rules/domain-model.md`
  (the new terms scenario, run, cause) and `HARNESS.md` (the sensor change of decision 16) belong to the controller and are
  listed in the PR.
