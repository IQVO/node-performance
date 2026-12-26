package kafka

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/claudioed/node-performance/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/node-performance/internal/analytics/report"
)

const secretValue = "secret-payload-value"

func TestDecodeErrorsNeverQuoteThePayload(t *testing.T) {
	payload := map[string]any{"nodeId": 42, "note": secretValue, "computedAt": secretValue}
	value := event(t, "e1", probeType, payload)
	e, err := cloudevents.Decode(value)
	if err != nil {
		t.Fatal(err)
	}

	_, consumerErr := decodeData[analyticsData](e)
	_, projectorErr := toEvent(report.KindScorecardUpdated, e)
	for _, err := range []error{consumerErr, projectorErr} {
		if err == nil || strings.Contains(err.Error(), secretValue) {
			t.Errorf("error = %v, want one that does not quote the payload", err)
		}
	}
	if !errors.Is(consumerErr, errBadPayload) {
		t.Errorf("error = %v, want errBadPayload", consumerErr)
	}

	var logs bytes.Buffer
	c := &Consumer{Name: "probe", Topic: "t", Logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	if err := c.HandleMessage(context.Background(), []byte(`{"specversion":"1.0","time":"`+secretValue+`"}`)); err != nil {
		t.Fatal(err)
	}
	if logs.Len() == 0 || strings.Contains(logs.String(), secretValue) {
		t.Errorf("log = %q, want a line without the payload", logs.String())
	}
}

func TestDeadLetterHasItsOwnProducerSpanInTheFailedTrace(t *testing.T) {
	tp, prop := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	t.Cleanup(func() { otel.SetTracerProvider(tp); otel.SetTextMapPropagator(prop) })
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	otel.SetTracerProvider(provider)
	otel.SetTextMapPropagator(propagation.TraceContext{})

	_, parent := provider.Tracer("test").Start(context.Background(), "consume")
	parent.End()
	dlq := &fakeDLQ{}
	msg := kafkago.Message{Topic: "t", Headers: []kafkago.Header{{Key: "traceparent", Value: []byte(publisherTraceparent)}}}
	failed := spanError{error: errBoom, sc: parent.SpanContext()}
	if err := publishDeadLetter(withSpanOf(context.Background(), failed), dlq, "t.dlq", msg, failed); err != nil {
		t.Fatal(err)
	}

	spans := recorder.Ended()
	publish := spans[len(spans)-1]
	if publish.Name() != "t.dlq publish" || publish.Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Fatalf("span = %q parent %s, want the dead-letter publish under the consume span", publish.Name(), publish.Parent().SpanID())
	}
	sent := headerCarrier{headers: dlq.got[0].Headers}.Get("traceparent")
	if !strings.Contains(sent, publish.SpanContext().SpanID().String()) {
		t.Errorf("traceparent = %q, want the publish span's", sent)
	}
	if string(msg.Headers[0].Value) != publisherTraceparent {
		t.Error("the original message's headers were mutated")
	}
}
