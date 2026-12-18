# Property-based and fuzz tests

> Fleet rule: `.claude/rules/fleet/property-and-fuzz-testing.md`. Run: `make prop` (rapid, 1000 checks), `make fuzz-smoke` (every `Fuzz*`, 10s each).

## Fuzz targets (Go native fuzzing)

| Target | Package | Contract |
|---|---|---|
| `FuzzParseRobotURI` | `internal/adapters/inbound/mcp` | FuzzParseRobotURI: a model-supplied resource URI either yields exactly the one non-empty serialNumber that follows the scheme (and the URI is scheme + serial), or an error that carries no CR or LF (the error is logged: no forged l |
| `FuzzToolRawArguments` | `internal/adapters/inbound/mcp` | FuzzToolRawArguments: any bytes as the arguments of any tool never panic the server, and the session still serves a read afterwards. Arguments that break the input schema are answered with a protocol error, never a crash. |
| `FuzzFaultToolArguments` | `internal/adapters/inbound/mcp` | FuzzFaultToolArguments: schema-valid arguments of the fault tools are always answered with a tool result, never a protocol error; a failure is a slugged "<slug>: <detail>" line without CR or LF, so a model-supplied target cannot f |
| `FuzzAdminBody` | `internal/adapters/inbound/http` | FuzzAdminBody: any body on any command endpoint is answered with a 2xx or a problem document, never a 5xx, with or without an Idempotency-Key; with a valid key the same request is answered the same way twice (replayed, or run agai |
| `FuzzValidKey` | `internal/adapters/inbound/http` | FuzzValidKey: validKey is exactly the documented pattern ^[!-~]([ -~]*[!-~])?$ with 1 to 128 bytes. |
| `FuzzDecodeCursor` | `internal/adapters/inbound/http/page` | FuzzDecodeCursor: any string is either rejected with ErrInvalidCursor or decodes to a position with a non-empty id that re-encodes to a cursor decoding to the same position. |
| `FuzzLimitAndCursorQuery` | `internal/adapters/inbound/http/page` | FuzzLimitAndCursorQuery: any raw query string never panics the query readers, and Limit only ever returns a value inside 1..MaxLimit. |
| `FuzzTelegramDecode` | `internal/adapters/telegram` | FuzzTelegramDecode: for any bytes Decode never panics. A decoded telegram has an id, a known type and every field its type requires, and survives Encode -> Decode (the timestamp to the millisecond). A refusal is a MALFORMED error  |
| `FuzzRobotGatewayRawMessage` | `internal/adapters/mqtt` | FuzzRobotGatewayRawMessage: any payload on a robot's order or instantActions topic never panics, whatever the robot does with it; every state the robot publishes afterwards (it is stepped on) maps to a message that marshals to JSO |
| `FuzzAsrsGatewayRawMessage` | `internal/adapters/mqtt` | FuzzAsrsGatewayRawMessage: any payload on the down topic never panics and every telegram the gateway answers with is a valid telegram; handling the same bytes twice (a retransmission) gets the very same answer back (the dedup cach |
| `FuzzApplyFault` | `internal/application/engine` | FuzzApplyFault is the same contract for arbitrary fault fields. |
| `FuzzWorldYAML` | `internal/application/engine` | FuzzWorldYAML: any world file never panics the loader, the scenario compiler or the first minutes of simulation. A world that builds has one robot and one AS/RS per entry; a compiled scenario is in time order within the declared b |

## Properties (pgregory.net/rapid)

| Test | Package | Property |
|---|---|---|
| `TestToOrderProp` | `internal/adapters/vda5050` | TestToOrderProp: ToOrder keeps every id, sequence id, flag, position and action of a wire order, maps an absent maxSpeed to 0 (no limit) and renders action parameters as strings; it survives a JSON round trip of the wire order. |
| `TestToOrderRefusalsProp` | `internal/adapters/vda5050` | TestToOrderRefusalsProp: a node without nodePosition and an edge with actions are refused, and the refusal names no partial order. |
| `TestFromStateProp` | `internal/adapters/vda5050` | TestFromStateProp: the state message mirrors the robot snapshot: every node, edge, action state and error is carried over in order, the load shows only while one is carried, and the arrays the schema requires are never null. |
| `TestRobotsPaginationProp` | `internal/adapters/inbound/http` | TestRobotsPaginationProp: paging GET /robots with any limit visits every robot exactly once, in serial order, every page but the last is full, and the last page has no cursor. |
| `TestIdempotencyReplayProp` | `internal/adapters/inbound/http` | TestIdempotencyReplayProp: the same key with the same request runs the command once and replays the answer; the same key with another body is refused as reused and runs nothing. |
| `TestCursorRoundTripProp` | `internal/adapters/inbound/http/page` | TestCursorRoundTripProp: Decode(Encode(p)) == p for every position with a non-empty id. |
| `TestPagesConcatenateToTheFullListProp` | `internal/adapters/inbound/http/page` | TestPagesConcatenateToTheFullListProp: walking a keyset-ordered collection page by page returns every row once, in order, never more than `limit` per page, and ends on a page without a cursor. |
| `TestLimitProp` | `internal/adapters/inbound/http/page` | TestLimitProp: Limit accepts exactly the integers 1..MaxLimit and rejects everything else. |
| `TestTelegramRoundTripProp` | `internal/adapters/telegram` | TestTelegramRoundTripProp: Decode(Encode(t)) == t for every valid telegram (the timestamp to the millisecond), and Encode refuses a telegram that lacks a required field. |
| `TestTelegramRequiredFieldProp` | `internal/adapters/telegram` | TestTelegramRequiredFieldProp: blanking any one required field makes Encode and Decode refuse it. |
| `TestReasonCodeProp` | `internal/adapters/telegram` | TestReasonCodeProp: an ACK reason is the error text up to the first ':' or newline, trimmed. |
| `TestDedupProp` | `internal/adapters/telegram` | TestDedupProp: Dedup keeps the ACK of the last `capacity` distinct ids, the first ACK remembered for an id wins, and an evicted id is forgotten. |
| `TestRetransmitterProp` | `internal/adapters/telegram` | TestRetransmitterProp: an unacknowledged telegram is resent exactly maxAttempts times, one interval apart and never early, then expires once; an acknowledged one is never resent. |
| `TestApplyFaultProp` | `internal/application/engine` | TestApplyFaultProp: ApplyFault validates the same way dry or not; a dry run changes nothing and reports what the real call then does (same value but Applied); a refusal changes nothing; repeating an applied fault reports no change |
| `TestSystemModelProp` | `internal/domain/asrs` | TestSystemModelProp: containers are conserved (seeded + placed - taken = at rest + in transit, each id in one place), every accepted job ends once (done, failed or cancelled), refusals carry the documented reason, and the units' s |
| `TestJobDurationProp` | `internal/domain/asrs` | TestJobDurationProp: a lone job takes exactly Base + PerLevel*level + PerSlot*slot of the deeper position (the source of a retrieve, or of a move that goes down): not done a moment before, done at that time. |
| `TestDoubleDeepBlockingProp` | `internal/domain/asrs` | TestDoubleDeepBlockingProp: in a double-deep rack a container at depth 2 can neither be retrieved nor moved, nor can a store go to depth 2, while depth 1 of the same slot is occupied: the job fails with POSITION_BLOCKED and change |
| `TestPortHandoffProp` | `internal/domain/asrs` | TestPortHandoffProp: a container at an output port can only be taken by its own id; a wrong id changes nothing, the right one empties the port, and a second take finds it empty. |
| `TestRobotModelProp` | `internal/domain/robot` | TestRobotModelProp: a state-machine test of Robot against a reference model of VDA 5050 order acceptance (new order, update, outdated/same update, rejection leaves the state alone, cancel), movement (never faster than the speed, h |
| `TestAdvanceMonotonicProp` | `internal/domain/simclock` | TestAdvanceMonotonicProp: after any sequence of Advance calls (negative ones included) the clock is exactly start + the sum of the positive durations, and never went backwards. |
| `TestScaleProp` | `internal/domain/simclock` | TestScaleProp: Scale is monotone in the real interval, never negative for a non-negative interval, zero for a non-positive speed, and the identity at speed 1. |

## Not covered, and why

- `internal/adapters/outbound/telemetry`, `cmd/emulator` wiring and the real MQTT client (`mqtt.Connect`, paho): need a broker; the `integration` build tag (testcontainers) covers them. The gateways' message handling is fuzzed through `dispatch`/`process` with the real engine and in-memory publishers.
- No Kafka consumers, no CloudEvents and no database exist here (CLAUDE.md rule 8), so there are no consumer or repository targets. REST bodies are decoded with `json.NewDecoder(...).Decode` (no `decodeStrict`/`decodeJSON`), so the `dec.More()` kit fix did not apply; trailing data after the first JSON value is accepted by those handlers (see Observations).
- `internal/config.Load` reads the process environment and a file; the YAML it parses (`FuzzWorldYAML`) and the scenario compiler are fuzzed directly.
- The scenario runner (`RunScenario` and its judging) is exercised only as a smoke step inside `FuzzWorldYAML`; it has no property of its own yet.

## Findings

- None. Every property and fuzz target ran clean against the unmodified code: no production code was changed in this PR.

## Observations (behavior left as is; for the owner)

1. **Seeding races a running job and loses a container.** `System.Seed` (REST `POST /asrs/{id}/seeds`) accepts a slot that a job in flight is about to write: the slot is still empty until the job finishes, so the job's `finish` overwrites the seed and the container vanishes. `TestSystemModelProp` found it (containers at rest + in transit != seeded + placed - taken); the model therefore only seeds slots no executing STORE/MOVE job targets. Seeding is documented as initial inventory, so this is only reachable by seeding while the system runs.
2. **A `startCharging` node action does not stop the robot within the same tick.** `Robot.Tick` checks `charging` only at the top, so after a `startCharging` action at a node the robot keeps driving the next edge for the rest of that tick (state then shows `driving` and `charging` together); from the next tick it stands still until `stopCharging`. Probed with a two-node order; the model's "held robot does not move" property is therefore stated on the charging flag at the start of the tick.
3. **Telegram timestamps near the end of year 9999.** `Decode` accepts `9999-12-31T23:59:59-01:00`; `Encode` writes the UTC instant, `10000-01-01T00:59:59.000Z`, which `Decode` rejects. `FuzzTelegramDecode` skips the round trip for UTC years outside 0000-9999.
4. **The world file has no upper bound on `aisles`.** `World.Build` allocates one unit per aisle at boot; `FuzzWorldYAML` skips worlds with more than 1000 aisles. Boot-time operator configuration only.
5. **REST command bodies accept trailing data** (`{} {"x":1}` is read as `{}`): the handlers use `json.NewDecoder(req.Body).Decode` without a second-token check. Left as is (contract), as in the other repos.

## Mutation checks

Each property was run against a deliberately broken copy of the code under test and failed (then the code was restored): robot (outdated vs same update, battery-empty guard, blocked guard, speed, drain, update splice, cancel keeping the order id, double pick, unbounded instant states/errors, first-node-released rule, empty-battery error), AS/RS (store keeping the port container, cancelling a running job, duration without the slot term, faulted unit not HELD, blocked retrieve, duplicate job, wrong container taken), telegram (dedup eviction, retransmit attempts, reason code, required `to`, millisecond layout, required id), HTTP (key validation, pagination `<=`, fingerprint ignoring the body, a handler panic), engine (dry run committing, scenario ordering), simclock, VDA 5050 mapping, MCP URI parser and the MCP error text (log forging).
