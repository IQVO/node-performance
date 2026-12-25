package httpobs_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/claudioed/node-performance/internal/adapters/httpobs"
)

func TestUseObservabilityExcludesProbes(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	reader := sdkmetric.NewManualReader()
	prevTP, prevMP := otel.GetTracerProvider(), otel.GetMeterProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetTracerProvider(prevTP); otel.SetMeterProvider(prevMP) })

	var logs bytes.Buffer
	r := chi.NewRouter()
	httpobs.UseObservability(r, "svc", slog.New(slog.NewJSONHandler(&logs, nil)), nil)
	ok := func(http.ResponseWriter, *http.Request) {}
	r.Get("/healthz", ok)
	r.Get("/readyz", ok)
	r.Get("/things/{id}", ok)

	get := func(path string) {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil))
	}
	get("/healthz")
	get("/readyz")
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	if len(spans.Ended()) != 0 || len(rm.ScopeMetrics) != 0 || logs.Len() != 0 {
		t.Fatalf("probes left telemetry: spans=%d metrics=%v logs=%q", len(spans.Ended()), rm.ScopeMetrics, logs.String())
	}

	get("/things/1")
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	if len(spans.Ended()) != 1 || len(rm.ScopeMetrics) == 0 || logs.Len() == 0 {
		t.Fatalf("a real request left no telemetry: spans=%d logs=%q", len(spans.Ended()), logs.String())
	}
}
