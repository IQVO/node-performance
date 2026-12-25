//go:build integration

package postgres_test

import (
	"context"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/node-performance/internal/adapters/outbound/postgres"
	"github.com/claudioed/node-performance/internal/testing/pgtest"
)

func TestPoolQueriesAreTracedWithoutParameterValues(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(noop.NewTracerProvider()) })

	pool, err := postgres.NewPool(context.Background(), pgtest.FreshURL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	ctx, parent := provider.Tracer("test").Start(context.Background(), "parent")
	var got string
	if err := pool.QueryRow(ctx, "SELECT $1::text", "secret-parameter").Scan(&got); err != nil {
		t.Fatal(err)
	}
	parent.End()

	found := false
	for _, span := range recorder.Ended() {
		if span.Parent().SpanID() != parent.SpanContext().SpanID() {
			continue
		}
		for _, attr := range span.Attributes() {
			found = found || strings.Contains(attr.Value.Emit(), "SELECT $1::text")
			if strings.Contains(attr.Value.Emit(), "secret-parameter") {
				t.Errorf("attribute %s carries a parameter value", attr.Key)
			}
		}
	}
	if !found {
		t.Error("no child span carries the statement")
	}
}
