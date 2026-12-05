package main

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"

	inboundmcp "github.com/IQVO/equipment-emulator/internal/adapters/inbound/mcp"
	"github.com/IQVO/equipment-emulator/internal/adapters/inbound/requestlog"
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
// The middleware order is the fleet observability standard, as on the admin API
// router: RequestID, otelchi (server span named after the route pattern), the
// request-duration histogram, RequestLogger, Recoverer. No auth middleware is
// ever added here (TestNoAuthMiddlewareReintroduced).
func newMCPRouter(mcpHandler http.Handler, logger *slog.Logger, serviceName string) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// Probe endpoints (/healthz) fire every few seconds per pod; excluding them
	// from otelchi spans and the otelchimetric RED histogram keeps dashboards and
	// traces free of health-check noise.
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return r.URL.Path != "/healthz" })))
	requestDuration := otelchimetric.NewServerRequestDuration(otelchimetric.NewBaseConfig(serviceName))
	r.Use(func(next http.Handler) http.Handler {
		instrumented := requestDuration(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/healthz" {
				next.ServeHTTP(w, req)
				return
			}
			instrumented.ServeHTTP(w, req)
		})
	})
	r.Use(requestlog.RequestLogger(logger))
	r.Use(middleware.Recoverer)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	r.Mount("/mcp", mcpHandler)
	r.Mount("/", mcpHandler)
	return r
}
