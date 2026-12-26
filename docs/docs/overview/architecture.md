---
id: architecture
title: Architecture
sidebar_position: 2
description: "The one binary, its hexagonal layers, the simulation loop and simulated time."
---

# Architecture

One binary, `cmd/emulator`, laid out like every fleet service (hexagonal, enforced by
`internal/architecture/architecture_test.go`), but with nothing behind the domain
except memory.

```mermaid
flowchart LR
  FC["amr-fleet-control<br/>(VDA 5050 master)"] -- "order, instantActions" --> RG
  RG -- "state, connection, factsheet" --> FC
  AC["asrs-control<br/>(WCS)"] -- "asrs/v1/id/down" --> AG
  AG -- "asrs/v1/id/up" --> AC
  T["tests / operators"] -- "admin REST" --> HTTP
  A["agents"] -- "MCP (MCP_ADDR)" --> MCP
  subgraph emulator["cmd/emulator"]
    RG["mqtt.RobotGateway<br/>+ vda5050 mapping"]
    AG["mqtt.AsrsGateway<br/>+ telegram handshake"]
    HTTP["inbound/http router"]
    MCP["inbound/mcp server"]
    ENG["engine.Engine"]
    DOM["domain: robot, asrs, simclock"]
    RG --> ENG
    AG --> ENG
    HTTP --> ENG
    MCP --> ENG
    ENG --> DOM
  end
```

## Layers

```text
cmd/emulator/                  wiring: config, gateways, engine, HTTP and MCP servers, tick loop
internal/domain/robot/         VDA 5050 robot model: orders, actions, battery, errors
internal/domain/asrs/          AS/RS model: rack positions, aisle units, ports, jobs
internal/domain/simclock/      monotonic simulated clock
internal/application/engine/   the world: steps devices, routes pick/drop to AS/RS ports, faults
internal/adapters/vda5050/     VDA 5050 v3 wire messages and mapping
internal/adapters/telegram/    telegram codec, ACK deduplication, retransmitter
internal/adapters/mqtt/        paho clients: one per robot, one per AS/RS; a span per message
internal/adapters/inbound/http admin REST API (chi), application/problem+json errors
internal/adapters/inbound/mcp  MCP server (ADRs 0007, 0008): 8 L1 reads, 4 L3 writes with dry_run, served on MCP_ADDR
internal/adapters/httpobs             HTTP observability chain of the admin API and the MCP listener
internal/adapters/outbound/telemetry  OpenTelemetry setup, trace-correlated logs, the emulator's metrics (ADR 0005)
internal/config/               environment and world file
```

The domain depends on nothing internal but domain; the application only on domain;
adapters never on each other; only `cmd/` wires layers. `make arch-test` runs the
fitness tests.

## The simulation loop

`cmd/emulator/main.go` builds the world from `WORLD_FILE`, connects the gateways,
announces every robot (`ONLINE`, factsheet, state) and then, every `TICK_INTERVAL` of
wall time, calls `engine.Step` with `TICK_INTERVAL × SIM_SPEED` of simulated time.
A step drives robots along their released nodes, runs their actions, drains and
charges batteries, advances AS/RS jobs and publishes what changed. A running fault
scenario ([ADR 0008](/docs/adr/0008-named-fault-scenarios-and-ground-truth)) is driven
from the same step: its due steps fire right after the clock moves, and the world is
observed after the robots and AS/RS ticked.

A robot's `pick` or `drop` at a node that the world file maps to an AS/RS port
(`ports[].nodeId`) moves the container between the robot and the port; that is the
only coupling between the two devices.

Gateways are built before the engine they call into: until the engine is set,
`cmd/emulator/proxy.go` answers every command with the transient `NOT_READY`.

## Simulated time

`internal/domain/simclock` is advanced only by the engine. Every published message
carries simulated time, except the robots' static `CONNECTION_BROKEN` last will. The
AS/RS retransmit timer (2 s, 3 attempts) runs on real time because it is a property
of the wire. At `SIM_SPEED` 10 a shift runs in a tenth of its length. See
[ADR 0004](/docs/adr/0004-simulated-time-fault-injection-and-admin-api).

## State

All state is in memory. A restart resets the world to the world file: no
persistence, no recovery. Tests seed rack stock with `POST /asrs/{asrsId}/seeds`.
