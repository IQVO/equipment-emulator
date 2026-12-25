package mcp_test

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"
)

func TestEveryToolCallIsOneSpanWithBoundedNameAndNoErrorText(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })
	h := newHarness(t)
	ctx := context.Background()

	listed, err := h.session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		rec.Reset()
		_, _ = h.session.CallTool(ctx, &sdk.CallToolParams{Name: tool.Name})
		spans := rec.Ended()
		if len(spans) != 1 || spans[0].Name() != "tools/call "+tool.Name {
			t.Fatalf("%s: spans = %v", tool.Name, spans)
		}
	}

	for name, params := range map[string]*sdk.CallToolParams{
		"tools/call get_robot": {Name: "get_robot", Arguments: map[string]any{"serialNumber": "SECRET"}},
		"tools/call unknown":   {Name: "SECRET_tool"},
	} {
		rec.Reset()
		_, _ = h.session.CallTool(ctx, params)
		spans := rec.Ended()
		if len(spans) != 1 || spans[0].Name() != name || spans[0].Status().Code != codes.Error {
			t.Fatalf("%s: spans = %v", name, spans)
		}
		if s := spans[0]; strings.Contains(s.Status().Description, "SECRET") || len(s.Events()) != 0 {
			t.Errorf("%s: span leaks the caller's input: %v %v", name, s.Status(), s.Events())
		}
	}
}
