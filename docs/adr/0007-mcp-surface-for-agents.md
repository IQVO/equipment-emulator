# ADR 0007: An MCP surface for agents, served by cmd/emulator on a second listener

- Status: Accepted (2026-12-02). Amends [ADR 0001](/docs/adr/0001-emulator-role-and-boundaries) item 6 (the MCP server
  is no longer "absent by decision") and applies the fleet agent rules (`agent-authority`, `no-auth-and-mcp`) to a
  service that is not a bounded context. Plan: warehouse-systems `.hermes/plans/2026-12-02_073500-agentic-gap-mcp-agents.md`
  section 4.6 (items EE-M1 and EE-M2); decision 4a of the pinned contracts. Builds on
  [ADR 0004](/docs/adr/0004-simulated-time-fault-injection-and-admin-api) (the use cases it exposes).

## Context

The emulator is the controllable, ground-truth world the WCS control agents (`amr-fleet-control`, `asrs-control`,
`warehouse-ops-agent`) are tested against. An agent that can read that world and switch a fault on and off, on a
human's approval, can run a fault drill without a person at a `curl` prompt. ADR 0001 ruled out an MCP server because
agents "work with the WCS contexts, not with the devices"; the agentic plan reverses that for one reason: the
simulated world is what a control agent's diagnosis can be scored against.

Two fleet rules shape the answer. The MCP rule says an MCP server is an additive inbound adapter in **its own binary**
(`cmd/mcp`). That rule assumes the state lives in a database both processes reach. Here **all state is in the
emulator's memory** (robots, racks, faults, the simulated clock): a second process would have nothing to read, and a
bridge between the two would be a new REST API in front of the REST API. The agent-authority rule says every tool
declares L1 to L4 and a write is L3 on human approval.

## Decision

1. **Same process, second listener.** `cmd/emulator` serves the MCP server on `MCP_ADDR` (default `:8090`; an
   **empty** value disables it; it must differ from `HTTP_ADDR`). It is Streamable HTTP, stateless (no
   `Mcp-Session-Id`, answers the 2026-07-28 `server/discover` handshake and legacy `initialize`), mounted at `/mcp` and
   `/`, with `/healthz` next to it, behind the same request-id, trace, duration, access-log and recover middleware as the
   admin router. This is the **one deliberate deviation** from "MCP in a separate cmd/mcp binary". It is enforced the
   other way round: `TestMCPAdapterIsWiredOnlyByTheEmulatorCommand` fails if `cmd/mcp` exists or any other command
   imports the adapter.
2. **An inbound adapter over the same use cases.** `internal/adapters/inbound/mcp` depends on `internal/application/engine`
   and the domain only, like the admin REST adapter beside it, and **never imports it**
   (`TestMCPAdapterDependencyRule`, the fleet's, plus `TestMCPAdapterStaysInsideTheEmulatorBoundary`: no sibling
   adapter, no MQTT client, no Kafka or SQL client, no outbound `net/http`). It reaches the engine through a seven-method
   `Emulator` interface; `HandleOrder`, `HandleInstantActions`, `SubmitJob`, `CancelJob`, `Seed`, `PlaceAtPort` and `Step`
   are not in it, and a governance test fails on a reference to any of them: an agent never orders a robot, submits a PLC
   job, seeds stock or drives the clock. Robots and PLCs are commanded only over MQTT, as on the shop floor
   ([ADR 0004](/docs/adr/0004-simulated-time-fault-injection-and-admin-api)).
3. **Eight tools, typed and risk-tagged** (metadata `com.warehouse/authority`; the registry is pinned by a golden file):

   | Tool | Level | What it does |
   | --- | --- | --- |
   | `list_robots`, `get_robot` | L1 | the admin API's `GET /robots`, plus connection state and the faults injected on each robot |
   | `get_asrs` | L1 | the admin API's `GET /asrs/{asrsId}`, plus the faults injected on it |
   | `list_faults` | L1 | the faults switched on now, the injected cause behind the states above |
   | `get_clock` | L1 | the simulated time and its speed (`SIM_SPEED`) |
   | `inject_fault`, `clear_fault` | L3 | switch a fault on or off; `dry_run` returns exactly what would change |
   | `reset_world` | L3, destructive | rebuild the world from the world file; needs `confirm=true`, supports `dry_run` |

   Plus one resource (`warehouse://equipment-emulator/robots/{serialNumber}`, the `get_robot` view) and one prompt
   (`run_fault_drill`, the SOP: read, propose with `dry_run`, inject on approval, observe, clear on approval, confirm
   recovery), as the fleet's AS-3 asks.
4. **Fault kinds are the model's own**: `ROBOT_BLOCKED`, `ROBOT_BATTERY` (needs `value`, 0 to 100), `ROBOT_DISCONNECT`,
   `ASRS_UNIT` (needs `aisle`), `ASRS_NO_READ` (needs `port`, an output port). An unknown kind is refused
   (`unknown-fault-kind`), exactly as `POST /faults` refuses it; an unknown robot or AS/RS id is `robot-not-found` or
   `asrs-not-found`, never an empty answer. The error slugs are the REST problem `code`s, prefixed in the tool text
   (`<slug>: <detail>`), so a client sees one vocabulary over both surfaces; an unexpected error is logged and answered
   generically, never with a broker address.
5. **Read-only by default, dry run for every write, no hidden state.** Nothing changes unless an L3 tool is called without
   `dry_run`. A dry run runs the same validation as the real call and returns `{applied: false, changed, before, after,
   effects}`; the real call returns the same fields with `applied: true`, and a test asserts the two descriptions are
   equal. `reset_world` without `confirm=true` and without `dry_run` is refused (`confirmation-required`). The adapter keeps
   no state: the engine's fault record (new, `ActiveFaults`) is the one list of what is switched on, updated by the REST
   path and the MCP path alike, and cleared by a reset. Repeating a call converges.
6. **What reset_world is.** It rebuilds every robot and AS/RS from the world file: positions, charge and orders back to
   the start, racks and ports empty, PLC jobs gone, every fault cleared; the robots announce themselves again (`ONLINE`,
   factsheet, state). **Simulated time is not reset**: it only moves forward, so every published timestamp stays
   monotonic for the systems under test.
7. **No auth, no sibling calls, no Kafka, no Postgres, no A2A.** The surface is unauthenticated like every fleet endpoint
   (fleet decision 2026-09-11); the L3 confirmation lives in the client. The emulator runs only in development, CI and the
   test namespace; anything that reaches `MCP_ADDR` can inject faults, as it can on `HTTP_ADDR`. There is no A2A agent
   (no simulator has one; the emulator may not call siblings, so it could not act as a client).
8. **Packaging.** The chart renders `MCP_ADDR` always (empty while `mcp.enabled` is false, which is the default, because an
   unset variable would mean `:8090`) and, with `mcp.enabled`, the container port and the Service port `mcp`. The chart has
   no route family, so it renders no HTTPRoute: when infra wants the surface reachable through the Agent Router, the route
   carries no `konghq.com` annotation and takes its `parentRefs` from the platform anchor.

## Consequences

- An agent can run the fault drill of the plan's verification: inject a robot fault over MCP, watch it in the robot's
  VDA 5050 `state` on the broker, clear it, watch the state recover. `cmd/emulator/mcp_integration_test.go` does exactly
  that against a Mosquitto testcontainer (build tag `integration`).
- Two differences from the admin REST API, on purpose. `reset_world` has no REST equivalent (the REST API has no reset).
  `clear_fault` on `ROBOT_BATTERY` drops the fault record and leaves the charge alone, where `POST /faults` with
  `active: false` sets the charge to its `value`. Neither widens what a fault can do: both stay inside the world file's
  own model.
- `POST /faults` now also feeds the fault record, so `list_faults` and the per-robot `faults` list are true whichever
  surface injected the fault. A fault injected before this change was not recorded; a restart starts clean anyway.
- The emulator process now has two listeners: a listen failure of either stops the process (non-zero exit), and shutdown
  stops both.
- The guides that say "speaks only MQTT and its admin REST API" (CLAUDE.md rule 4) and "no Kafka, no Postgres, no
  CloudEvents" (rule 8) need one sentence each for the MCP listener; they are owned by the controller and listed in the
  PR.
- Not here, on purpose: named scenarios, scenario results and ground truth for diagnosis (plan items EE-F1, EE-F2) are a
  later change with their own tools and their own ADR amendment.
