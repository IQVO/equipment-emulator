package mcp

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/IQVO/equipment-emulator/internal/adapters/inbound/mcp"

// tracedTools bounds the tool name on a span: the name is client-chosen.
var tracedTools = map[string]bool{
	"list_robots": true, "get_robot": true, "get_asrs": true, "list_faults": true, "get_clock": true,
	"explain_robot": true, "list_scenarios": true, "get_scenario_result": true, "run_scenario": true,
	"inject_fault": true, "clear_fault": true, "reset_world": true,
}

// traceToolCalls opens one span per tools/call, including those the SDK
// refuses. A failure is marked with a fixed class only: error texts quote the
// caller's arguments (ADR 0010).
func traceToolCalls(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		call, ok := req.(*mcp.CallToolRequest)
		if !ok || call.Params == nil {
			return next(ctx, method, req)
		}
		name := call.Params.Name
		if !tracedTools[name] {
			name = "unknown"
		}
		ctx, span := otel.Tracer(tracerName).Start(ctx, method+" "+name,
			trace.WithAttributes(attribute.String("mcp.method.name", method), attribute.String("gen_ai.tool.name", name)))
		defer span.End()
		res, err := next(ctx, method, req)
		failure := ""
		if err != nil {
			failure = "protocol_error"
		} else if r, ok := res.(*mcp.CallToolResult); ok && r.IsError {
			failure = "tool_error"
		}
		if failure != "" {
			span.SetAttributes(attribute.String("error.type", failure))
			span.SetStatus(codes.Error, failure)
		}
		return res, err
	}
}
