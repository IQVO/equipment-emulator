package httpobs

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"
)

// isProbe reports whether r is a liveness or readiness probe.
func isProbe(r *http.Request) bool {
	return r.URL.Path == "/healthz" || r.URL.Path == "/readyz"
}

// exceptProbes applies mw to every request but a probe.
func exceptProbes(mw func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		wrapped := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isProbe(r) {
				next.ServeHTTP(w, r)
				return
			}
			wrapped.ServeHTTP(w, r)
		})
	}
}

// Use installs the fleet chain on r: RequestID, the otelchi server span, the
// RED metrics, the access log, Recoverer. /healthz and /readyz get no span, no
// metric and no log line. Call it before any route is registered and after
// telemetry is set up: otelchimetric binds the global MeterProvider here.
func Use(r chi.Router, serviceName string, logger *slog.Logger) {
	metricCfg := otelchimetric.NewBaseConfig(serviceName)
	r.Use(middleware.RequestID)
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return !isProbe(r) })))
	r.Use(exceptProbes(otelchimetric.NewServerRequestDuration(metricCfg)))
	r.Use(exceptProbes(otelchimetric.NewServerActiveRequests(metricCfg)))
	r.Use(exceptProbes(RequestLogger(logger)))
	r.Use(middleware.Recoverer)
}
