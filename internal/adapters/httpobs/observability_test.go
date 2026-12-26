package httpobs_test

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/IQVO/equipment-emulator/internal/adapters/httpobs"
)

func TestProbesAreNeitherTracedMeasuredNorLogged(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	reader := sdkmetric.NewManualReader()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() {
		otel.SetTracerProvider(nooptrace.NewTracerProvider())
		otel.SetMeterProvider(noopmetric.NewMeterProvider())
	})

	var logs bytes.Buffer
	r := chi.NewRouter()
	httpobs.Use(r, "svc", slog.New(slog.NewJSONHandler(&logs, nil)))
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	r.Get("/healthz", ok)
	r.Get("/readyz", ok)
	r.Get("/work", ok)
	get := func(path string) {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}
	measured := func() int {
		var data metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &data); err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, sm := range data.ScopeMetrics {
			n += len(sm.Metrics)
		}
		return n
	}

	get("/healthz")
	get("/readyz")
	if len(spans.Ended()) != 0 || logs.Len() != 0 || measured() != 0 {
		t.Fatalf("probes left %d spans, %d metrics, logs %q", len(spans.Ended()), measured(), logs.String())
	}
	get("/work")
	if len(spans.Ended()) != 1 || logs.Len() == 0 || measured() == 0 {
		t.Errorf("a request left %d spans, %d metrics, logs %q", len(spans.Ended()), measured(), logs.String())
	}
}
