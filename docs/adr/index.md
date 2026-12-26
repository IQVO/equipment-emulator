---
id: index
title: Architecture decision records
sidebar_label: ADR index
slug: /
sidebar_position: 0
---

# Architecture decision records

The decisions of `equipment-emulator`, in the order they were taken. The ADR bodies are
immutable; a changed decision gets a new ADR that supersedes the old one. The
*Status* column is copied from each ADR's own status line.

| ADR | Title | Status |
| --- | --- | --- |
| [0001](/docs/adr/0001-emulator-role-and-boundaries) | The emulator is test infrastructure at ISA-95 L1/L0, not a bounded context | Accepted (2026-11-20). Design source: warehouse-docs `docs/wcs/implementation-handoff.md`, "Emulator scope". |
| [0002](/docs/adr/0002-vda5050-v3-robot-side-subset) | VDA 5050 v3 robot side, the implemented subset and its known gap | Accepted (2026-11-20). Builds on [ADR 0001](/docs/adr/0001-emulator-role-and-boundaries). |
| [0003](/docs/adr/0003-asrs-telegram-protocol-v1) | AS/RS telegram protocol v1, the PLC model and the handshake | Accepted (2026-11-20). Companion: IQVO/asrs-control ADR 0002 (its conformance). |
| [0004](/docs/adr/0004-simulated-time-fault-injection-and-admin-api) | Simulated time, fault injection and an unauthenticated admin REST API | Accepted (2026-11-20). Builds on [ADR 0001](/docs/adr/0001-emulator-role-and-boundaries) and [ADR 0003](/docs/adr/0003-asrs-telegram-protocol-v1). |
| [0005](/docs/adr/0005-opentelemetry-traces-and-metrics) | OpenTelemetry traces and metrics, per the fleet observability standard | Accepted (2026-11-20). Applies the fleet observability standard (outbound-shipping ADR 0008, inventory-storage ADR 0016) to the emulator; the telemetry package is the customer-returns / outbound-shipping shape. Builds on [ADR 0001](/docs/adr/0001-emulator-role-and-boundaries) and [ADR 0004](/docs/adr/0004-simulated-time-fault-injection-and-admin-api). |
| [0006](/docs/adr/0006-rest-guideline-on-the-admin-api) | The fleet REST guideline on the admin API (optional Idempotency-Key, keyset paging) | Accepted (2026-11-20). Applies the fleet REST API guideline (warehouse-docs `docs/standards/rest-api-guideline.md`, rules R1-R9) and the idempotency replay classes (warehouse-harness-template `docs/idempotency-replay-classes.md`) to the admin API of [ADR 0004](/docs/adr/0004-simulated-time-fault-injection-and-admin-api). Two deviations from the fleet are recorded here: the key is optional, and the store is in memory. |
| [0007](/docs/adr/0007-mcp-surface-for-agents) | An MCP surface for agents, served by cmd/emulator on a second listener (`MCP_ADDR`) | Accepted (2026-12-02). Amends [ADR 0001](/docs/adr/0001-emulator-role-and-boundaries) item 6; builds on [ADR 0004](/docs/adr/0004-simulated-time-fault-injection-and-admin-api). Deliberate deviation from the fleet's separate `cmd/mcp` binary: all state is in the emulator's memory. |
| [0008](/docs/adr/0008-named-fault-scenarios-and-ground-truth) | Named fault scenarios with results, and ground truth for diagnosis (`list_scenarios`, `run_scenario`, `get_scenario_result`, `explain_robot`) | Accepted (2026-12-02). Extends [ADR 0007](/docs/adr/0007-mcp-surface-for-agents) (tool budget eight to twelve); builds on [ADR 0004](/docs/adr/0004-simulated-time-fault-injection-and-admin-api); decides no REST parity against [ADR 0006](/docs/adr/0006-rest-guideline-on-the-admin-api). |
| [0009](/docs/adr/0009-robot-field-violation-fault-kind) | The `ROBOT_FIELD_VIOLATION` fault kind: a robot stops and reports `safetyState.fieldViolation`, never an error | Accepted (2026-12-03). Amends [ADR 0002](/docs/adr/0002-vda5050-v3-robot-side-subset) item 6 as its subset-change rule requires; extends the fault kinds of [ADR 0004](/docs/adr/0004-simulated-time-fault-injection-and-admin-api) and [ADR 0007](/docs/adr/0007-mcp-surface-for-agents) item 4, and the effect-and-recovery table of [ADR 0008](/docs/adr/0008-named-fault-scenarios-and-ground-truth) item 7. `messages.go` is unchanged. |
| [0010](/docs/adr/0010-observability-standard-v2) | Fleet observability standard v2 (`LOG_LEVEL`, probes excluded, MCP tool spans, no payload in logs or spans) | Accepted (2026-12-25). Extends [ADR 0005](/docs/adr/0005-opentelemetry-traces-and-metrics). |
