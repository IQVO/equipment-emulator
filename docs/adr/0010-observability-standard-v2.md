# ADR 0010: Fleet observability standard v2

- Status: Accepted (2026-12-25). Extends [ADR 0005](/docs/adr/0005-opentelemetry-traces-and-metrics); replaces its
  statement that the access-log middleware is the package `internal/adapters/inbound/requestlog`.

## Context

ADR 0005 gave the emulator traces, metrics and JSON logs. The fleet standard v2 asks for more: `LOG_LEVEL`,
both probes left out of telemetry, one span per MCP tool call, and no sender's payload in logs or spans.

## Decision

- `LOG_LEVEL` (`debug`, `info`, `warn`, `error`; default `info`) sets the log level. The chart renders it from
  `config.logLevel`.
- One HTTP chain, `httpobs.Use` (`internal/adapters/httpobs`), serves the admin API and the MCP listener.
  `/healthz` and `/readyz` produce no span, no HTTP metric and no access-log line.
- Every MCP `tools/call` is one span, `tools/call <tool>`, including calls the SDK refuses. A name that is not a
  tool of this server is `unknown`. A failure sets the status to `tool_error` or `protocol_error`, never the
  error text, which quotes the caller's arguments.
- MQTT decode errors are reported by class and field only. Sender-chosen identifiers are single-line and cut at
  200 bytes on log lines and spans. The NACK sent on the wire is unchanged.
- A consumer span is marked failed for a message the emulator could not handle or a command that failed, not
  for a robot's or PLC's refusal.

The emulator has no outbound HTTP client, database or Kafka, so those parts of the standard do not apply.

## Consequences

- A `503` from `/readyz` is no longer in the access log or the HTTP metrics; the kubelet's events and the MQTT
  connection state remain.
- A malformed message's log line no longer shows the offending value: read it on the broker.
- A new MCP tool must be added to the span name list; a test fails otherwise.
