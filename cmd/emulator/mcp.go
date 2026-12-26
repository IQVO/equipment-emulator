package main

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/IQVO/equipment-emulator/internal/adapters/httpobs"
	inboundmcp "github.com/IQVO/equipment-emulator/internal/adapters/inbound/mcp"
)

// newMCPServer builds the MCP listener (ADR 0007) over the engine the admin API
// drives, or nil when addr is empty (MCP_ADDR="" disables it). Build it after
// telemetry is set up: otelchimetric binds the global MeterProvider here.
func newMCPServer(addr string, e inboundmcp.Emulator, logger *slog.Logger, serviceName string) *http.Server {
	if addr == "" {
		return nil
	}
	handler := inboundmcp.Handler(inboundmcp.NewServer(inboundmcp.Deps{Emulator: e}))
	return &http.Server{Addr: addr, Handler: newMCPRouter(handler, logger, serviceName), ReadHeaderTimeout: 5 * time.Second}
}

// newMCPRouter wraps the MCP handler in a small chi router so the listener is
// deployable behind Kubernetes probes:
//
//   - GET /healthz  -> 200 {"status":"ok"} (open; liveness of the MCP listener).
//   - /mcp and /    -> the MCP Streamable HTTP handler. Both paths are served so a
//     client configured with ".../mcp" and one with the bare host both work.
//
// The chain is the shared one (httpobs.Use), as on the admin API router. No
// auth middleware is ever added here (TestNoAuthMiddlewareReintroduced).
func newMCPRouter(mcpHandler http.Handler, logger *slog.Logger, serviceName string) http.Handler {
	r := chi.NewRouter()
	httpobs.Use(r, serviceName, logger)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	r.Mount("/mcp", mcpHandler)
	r.Mount("/", mcpHandler)
	return r
}
