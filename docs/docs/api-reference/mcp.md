---
id: mcp
title: MCP tools
sidebar_position: 40
description: "The MCP server of the emulator: twelve tools, one resource, one prompt, on MCP_ADDR."
---

# MCP tools

The emulator serves an MCP server from the same process as the admin API, on `MCP_ADDR`
(default `:8090`; set it to empty to turn it off). The decision and the one deviation from the
fleet's separate `cmd/mcp` binary (all state is in the emulator's memory) are in
[ADR 0007](/docs/adr/0007-mcp-surface-for-agents). It is Streamable HTTP, stateless, mounted at `/mcp`
and `/`, unauthenticated like every fleet endpoint, and it runs only in development, CI and the
test namespace. Named fault scenarios, their results and the ground truth for diagnosis are
[ADR 0008](/docs/adr/0008-named-fault-scenarios-and-ground-truth). Every tool declares its level in the tool metadata `com.warehouse/authority`; the
whole registry is pinned by `internal/adapters/inbound/mcp/testdata/tool_registry.golden.json`.

## Reads (L1)

| Tool | Arguments | Answers |
| --- | --- | --- |
| `list_robots` | none | every robot: connected, order, last node, position, battery, load, `fieldViolation` (true while a `ROBOT_FIELD_VIOLATION` fault holds it; never an error), reported errors, injected faults |
| `get_robot` | `serialNumber` | one robot (the same fields); unknown: `robot-not-found` |
| `get_asrs` | `asrsId` | racks, ports, aisle unit states, queues and the injected faults; unknown: `asrs-not-found` |
| `list_faults` | none | the faults switched on now, sorted by kind and target |
| `get_clock` | none | the simulated time and its speed (`SIM_SPEED`) |
| `explain_robot` | `serialNumber` | ground truth for diagnosis: the injected cause currently or last affecting the robot (fault, simulated time injected, source, cleared when and by what, the fields it explains); an empty list when nothing was injected; unknown: `robot-not-found` |
| `list_scenarios` | none | the named fault scenarios of the world file (name, description, seed, steps) and the recent runs (run id, scenario, status) |
| `get_scenario_result` | `runId` | a run's `status` (`pending`, `running`, `done`), its steps with simulated times, the orders received per robot, the state transitions of robots and AS/RS units, each injected fault's time to recovery and, when done, the verdict; unknown or evicted: `scenario-run-not-found` |

`get_asrs` also returns `causes`, the same ground truth for the faults injected on that AS/RS.

## Writes (L3: a human approves before the call)

Every write takes `dry_run`: `true` returns exactly what would change and changes nothing; omitted or
`false` applies it. Both return `{dryRun, applied, changed, op, fault, before, after, effects}`, so the proposal and the
result can be compared. Repeating a call converges.

| Tool | Arguments | Notes |
| --- | --- | --- |
| `inject_fault` | `kind`, `target`, `aisle` (ASRS_UNIT), `port` (ASRS_NO_READ), `value` (ROBOT_BATTERY, 0 to 100), `dry_run` | kinds: `ROBOT_BLOCKED`, `ROBOT_FIELD_VIOLATION` (a person in the protective field: the robot stops and reports `fieldViolation: true` in `get_robot`, with no error), `ROBOT_BATTERY`, `ROBOT_DISCONNECT`, `ASRS_UNIT`, `ASRS_NO_READ`; anything else: `unknown-fault-kind` |
| `clear_fault` | `kind`, `target`, `aisle`, `port`, `dry_run` | clearing a clear fault is `changed: false`; clearing `ROBOT_BATTERY` drops the record and leaves the charge |
| `run_scenario` | `scenario`, `dry_run` | starts a named scenario (one run at a time: `scenario-already-running`); a dry run returns the exact timeline, each step with the simulated time it would fire at, and changes nothing; the real call returns the same fields and the `runId` |
| `reset_world` | `confirm`, `dry_run` | destructive: rebuilds the world from the world file, dropping every fault, container, PLC job and scenario run; needs `confirm: true` unless `dry_run`; simulated time is not reset |

## Scenarios and ground truth

A scenario is a seeded fault timeline in the world file (`scenarios:`, see
[Configuration](/docs/operations/configuration)). A run is driven by the simulated clock, so the same
scenario with the same tick gives the same result. What `get_scenario_result` reports is what the emulator
itself observed (the VDA 5050 orders that reached it, the states it was in, when each fault showed and ended);
the verdict is computed from that and nothing else. Results are kept in memory (the newest `SCENARIO_HISTORY`
runs, default 20) and `reset_world` drops them. `explain_robot` and `get_asrs` name the injected cause with its
source: a manual injection (`admin-api` or `mcp`) or a scenario with its run and step.

## Resource and prompt

- Resource template `warehouse://equipment-emulator/robots/{serialNumber}`: the `get_robot` view as JSON.
- Prompt `run_fault_drill(serialNumber)`: the SOP to read, propose with `dry_run`, inject on approval, observe, clear on approval and confirm recovery.

## Errors

A failed call is an `isError` tool result whose text is `<slug>: <detail>`. The slugs are the admin API's problem
`code`s (`robot-not-found`, `asrs-not-found`, `unknown-fault-kind`, `unknown-port`, `wrong-port-kind`,
`invalid-position`, `command-not-applied`) plus `bad-request`, `confirmation-required`, `internal-error` and, for scenarios,
`scenario-not-found`, `scenario-run-not-found` and `scenario-already-running`.

## What it cannot do

It cannot order a robot, submit a PLC job, seed stock, place a container or move the clock: robots and PLCs are
commanded only over MQTT, and seeding stays on the admin REST API. Scenarios, results and causes have no REST
endpoint ([ADR 0008](/docs/adr/0008-named-fault-scenarios-and-ground-truth), decision 14).
