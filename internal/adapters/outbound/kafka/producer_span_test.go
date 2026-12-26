package kafka

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/claudioed/node-performance/internal/application/outbox"
)

func TestRelaySinkStartsOneProducerSpanPerMessageUnderTheStoredTrace(t *testing.T) {
	// Restoring the delegating global would keep this recorder installed.
	t.Cleanup(func() {
		otel.SetTracerProvider(noop.NewTracerProvider())
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator())
	})
	recorder := tracetest.NewSpanRecorder()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder)))
	otel.SetTextMapPropagator(propagation.TraceContext{})

	const stored = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	writer := &fakeWriter{}
	msg := outbox.Message{Topic: "t", Headers: []outbox.Header{{Key: "traceparent", Value: stored}}}
	if err := NewRelaySinkWithWriter(writer).Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	spans := recorder.Ended()
	if len(spans) != 1 || spans[0].SpanKind() != trace.SpanKindProducer || spans[0].Parent().SpanID().String() != "00f067aa0ba902b7" {
		t.Fatalf("spans = %v, want one producer span under the stored trace", spans)
	}
	sent := headerCarrier{headers: &writer.got[0].Headers}.Get("traceparent")
	if !strings.Contains(sent, spans[0].SpanContext().SpanID().String()) {
		t.Errorf("traceparent = %q, want the producer span's", sent)
	}

	writer.err = errors.New("broker down")
	if err := NewRelaySinkWithWriter(writer).Send(context.Background(), msg); err == nil {
		t.Fatal("want the write error")
	}
	if last := recorder.Ended()[1]; last.Status().Code != codes.Error {
		t.Errorf("status = %v, want Error", last.Status())
	}
}
