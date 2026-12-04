# ADR 0009: The ROBOT_FIELD_VIOLATION fault kind, reported in safetyState and never as an error

- Status: Accepted (2026-12-03). Amends [ADR 0002](/docs/adr/0002-vda5050-v3-robot-side-subset) item 6 (its
  "`safetyState` never reports an emergency stop or field violation") the way ADR 0002's own *Consequences*
  require for a subset change ("a change to the subset updates `docs/vda5050-subset.md`, the AsyncAPI document
  and, if behaviour changes, a new ADR"); extends the fault kinds of
  [ADR 0004](/docs/adr/0004-simulated-time-fault-injection-and-admin-api) and
  [ADR 0007](/docs/adr/0007-mcp-surface-for-agents) item 4, and the effect-and-recovery table of
  [ADR 0008](/docs/adr/0008-named-fault-scenarios-and-ground-truth) item 7. Those bodies stay as written; this
  ADR is the record of the change. Plan: warehouse-systems
  `.hermes/plans/2026-12-03_211026-mixed-traffic-area-control.md`, task E1.

## Context

`amr-fleet-control` is a VDA 5050 master control. VDA 5050 v3.0.0 gives a robot two different ways to say it has
stopped for a safety reason: `safetyState.fieldViolation` ("Protective field violation (e.g., by laser or
bumper)") and an `errors[]` entry. The emulator could only produce the second: `safetyState` was a constant
`{activeEmergencyStop: NONE, fieldViolation: false}` (`internal/adapters/vda5050/mapping.go`, `FromState`), and
every fault a robot can have showed as an error (`ROBOT_BLOCKED` `CRITICAL`, `BATTERY_EMPTY` `FATAL`). A master
control that never reads `safetyState` therefore passed every drill against the emulator, although on a real
robot a person stepping into the protective field is reported exactly there and nowhere else.

A supervisor has to be able to simulate a person standing in a robot's protective field, so that
`amr-fleet-control` can be proven to read the VDA 5050 safety state.

None of this is a safety function. A person is protected by the robot's own safety-rated scanner and stop
circuit.

## Decision

1. **A sixth fault kind, `ROBOT_FIELD_VIOLATION`.** No parameters; `target` is a robot serial number. An unknown
   target is refused exactly as for `ROBOT_BLOCKED` (404 `robot-not-found` on REST, `robot-not-found` on MCP), an
   unknown kind as before (422 `unknown-fault-kind`). The kind is listed wherever the five are: the admin API's
   `kind` enumeration (`apis/openapi.yaml`), the named-scenario validator (`World.CompileScenarios`), the MCP
   `inject_fault` / `clear_fault` schemas and descriptions, the server instructions and the `run_fault_drill` SOP.
2. **Inject: stop and report the safety state.** The robot stops where it is (`driving: false`), keeps its order,
   its position and its route index, and its VDA 5050 state reports `safetyState.fieldViolation: true`. It adds
   **no `errors[]` entry** (below). `activeEmergencyStop` stays `"NONE"`, `operatingMode` stays `AUTOMATIC`,
   `paused` stays `false`. Like `ROBOT_BLOCKED`, nothing is forced onto the broker: the state is published in the
   robot's next simulation step, when the published state differs from the last one
   (`internal/application/engine/inject.go`, `injectLocked`; the dry-run text says "in its next VDA 5050 state").
3. **Clear: report the field clear and resume.** `fieldViolation: false`; the same order resumes from the current
   mid-edge position. No order is re-issued, `lastNodeId` does not change.
4. **Read models that show a robot gain `fieldViolation`.** The admin REST `GET /robots` item, the MCP
   `list_robots` / `get_robot` output and the robot read-model resource carry a `fieldViolation` boolean (always
   present, the surface's casing); `explain_robot` names `fieldViolation` and `driving` as the fields the fault
   explains. The HTTP problem catalogue and the MCP error slugs do not change: `unknown-fault-kind` is generic.
5. **`internal/adapters/vda5050/messages.go` does not change.** It is byte-equal to `amr-fleet-control`'s copy;
   its `SafetyState` struct already carried `FieldViolation bool` (`fieldViolation`), which `FromState` now fills
   from the robot's snapshot (`robot.State.FieldViolation`, set by `robot.SetFieldViolation`).
6. **Deploy safety.** `config/world.example.yaml` and the chart's default scenario (`charts/*/values.yaml`) are
   not changed: the image running on the cluster refuses an unknown fault kind at boot, and ArgoCD renders the
   chart from this repository's `develop`. A named drill scenario on this kind is not part of this decision; the
   scenario tests build their world in test code.

### Why there is no `errors[]` entry

VDA 5050 reserves `safetyState.fieldViolation` for a protective-field violation and reports a breach of a
fleet-control zone (a `zoneSet` rule) as the error `BLOCKED_ZONE_VIOLATION` `CRITICAL`. A person in the protective
field is the first case, so the emulator reports it the first way. The point of the drill is to prove that
`amr-fleet-control` reads `safetyState`: an emulator that also added an `errors[]` entry would let a master
control pass on `errors` alone, which is exactly the gap the drill exists to find. Two consequences are
deliberate: a robot in this state is not an "error" robot (telemetry classifies by error level and is
unchanged), and the VDA 5050 `errorType` enumeration of ADR 0002 item 5 gains nothing.

### What the scenario observer reports (ADR 0008, extended)

- **Label.** A field-violated robot is labelled `SAFETY:FIELD_VIOLATION`, never `ERROR:...`: the `ERROR:<types>`
  label lists what `errors[]` carries, and this state carries none. The label keeps that convention's shape
  (`<source>:<what>`) and names the VDA 5050 object the state comes from, so a result's transitions read
  `DRIVING>SAFETY:FIELD_VIOLATION>DRIVING` and a diagnosis is not sent looking for an error type that does not
  exist. A robot that is also blocked keeps `ERROR:ROBOT_BLOCKED` until the block is cleared.
- **Effect and recovery.** The effect shows when the snapshot reports the flag; the fault has recovered when it
  was cleared, the flag is `false` and, if the robot was driving when it was violated, it is driving again or has
  nothing released left. `explains` is `fieldViolation` and `driving`.

## Consequences

- `docs/vda5050-subset.md` no longer says `safetyState` never reports a field violation; `apis/asyncapi.yaml`
  describes the two safety fields (the schema was already a free boolean and stays one); `apis/openapi.yaml` adds
  the kind and the `fieldViolation` property (additive: `oasdiff breaking` and the AsyncAPI gate report nothing
  against the previous revision).
- Everything ADR 0002 item 6 says otherwise still holds: `operatingMode` is always `AUTOMATIC`, `paused` is
  always `false`, `HIBERNATING` is never published, the factsheet is the same subset, `errors` and
  `instantActionStates` keep the 50 most recent entries. There is still no emergency stop, no pause and no zone.
- The emulator proves a master control reads `safetyState`; it does not prove anything about a real robot's
  protective field. None of this is a safety function. A person is protected by the robot's own safety-rated
  scanner and stop circuit.
