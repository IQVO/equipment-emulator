---
id: mcp
title: MCP tools
sidebar_position: 40
description: "The MCP server of the emulator: eight tools, one resource, one prompt, on MCP_ADDR."
---

# MCP tools

The emulator serves an MCP server from the same process as the admin API, on `MCP_ADDR`
(default `:8090`; set it to empty to turn it off). The decision and the one deviation from the
fleet's separate `cmd/mcp` binary (all state is in the emulator's memory) are in
[ADR 0007](/docs/adr/0007-mcp-surface-for-agents). It is Streamable HTTP, stateless, mounted at `/mcp`
and `/`, unauthenticated like every fleet endpoint, and it runs only in development, CI and the
test namespace. Every tool declares its level in the tool metadata `com.warehouse/authority`; the
whole registry is pinned by `internal/adapters/inbound/mcp/testdata/tool_registry.golden.json`.

## Reads (L1)

| Tool | Arguments | Answers |
| --- | --- | --- |
| `list_robots` | none | every robot: connected, order, last node, position, battery, load, reported errors, injected faults |
| `get_robot` | `serialNumber` | one robot (the same fields); unknown: `robot-not-found` |
| `get_asrs` | `asrsId` | racks, ports, aisle unit states, queues and the injected faults; unknown: `asrs-not-found` |
| `list_faults` | none | the faults switched on now, sorted by kind and target |
| `get_clock` | none | the simulated time and its speed (`SIM_SPEED`) |

## Writes (L3: a human approves before the call)

Every write takes `dry_run`: `true` returns exactly what would change and changes nothing; omitted or
`false` applies it. Both return `{dryRun, applied, changed, op, fault, before, after, effects}`, so the proposal and the
result can be compared. Repeating a call converges.

| Tool | Arguments | Notes |
| --- | --- | --- |
| `inject_fault` | `kind`, `target`, `aisle` (ASRS_UNIT), `port` (ASRS_NO_READ), `value` (ROBOT_BATTERY, 0 to 100), `dry_run` | kinds: `ROBOT_BLOCKED`, `ROBOT_BATTERY`, `ROBOT_DISCONNECT`, `ASRS_UNIT`, `ASRS_NO_READ`; anything else: `unknown-fault-kind` |
| `clear_fault` | `kind`, `target`, `aisle`, `port`, `dry_run` | clearing a clear fault is `changed: false`; clearing `ROBOT_BATTERY` drops the record and leaves the charge |
| `reset_world` | `confirm`, `dry_run` | destructive: rebuilds the world from the world file, dropping every fault, container and PLC job; needs `confirm: true` unless `dry_run`; simulated time is not reset |

## Resource and prompt

- Resource template `warehouse://equipment-emulator/robots/{serialNumber}`: the `get_robot` view as JSON.
- Prompt `run_fault_drill(serialNumber)`: the SOP to read, propose with `dry_run`, inject on approval, observe, clear on approval and confirm recovery.

## Errors

A failed call is an `isError` tool result whose text is `<slug>: <detail>`. The slugs are the admin API's problem
`code`s (`robot-not-found`, `asrs-not-found`, `unknown-fault-kind`, `unknown-port`, `wrong-port-kind`,
`invalid-position`, `command-not-applied`) plus `bad-request`, `confirmation-required` and `internal-error`.

## What it cannot do

It cannot order a robot, submit a PLC job, seed stock, place a container or move the clock: robots and PLCs are
commanded only over MQTT, and seeding stays on the admin REST API. Named scenarios and ground-truth explanations
are not part of this surface yet.
