package kafka

import (
	"context"

	segmentio "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"
)

const producerTracerName = "node-performance/outbound/kafka"

// startProducerSpan starts the producer span of msg, parented to the trace the
// outbox stored in its headers, and replaces those headers with this span's
// context so the consumer parents on the publish. msg.Headers must be a slice
// the caller owns.
func startProducerSpan(ctx context.Context, msg *segmentio.Message) trace.Span {
	carrier := headerCarrier{headers: &msg.Headers}
	propagator := otel.GetTextMapPropagator()
	ctx = propagator.Extract(ctx, carrier)
	ctx, span := otel.Tracer(producerTracerName).Start(ctx, msg.Topic+" publish",
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(
			semconv.MessagingSystemKafka,
			semconv.MessagingDestinationName(msg.Topic),
			semconv.MessagingOperationName("publish"),
		))
	propagator.Inject(ctx, carrier)
	return span
}

// endProducerSpans records err, if any, on every span and ends them.
func endProducerSpans(spans []trace.Span, err error) {
	for _, span := range spans {
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "publish failed")
		}
		span.End()
	}
}

// headerCarrier adapts a kafka-go header slice to propagation.TextMapCarrier.
type headerCarrier struct{ headers *[]segmentio.Header }

var _ propagation.TextMapCarrier = headerCarrier{}

// Get returns the value of the first header with the given key, or "".
func (c headerCarrier) Get(key string) string {
	for _, h := range *c.headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

// Set replaces the first header with the given key, or appends one.
func (c headerCarrier) Set(key, value string) {
	for i := range *c.headers {
		if (*c.headers)[i].Key == key {
			(*c.headers)[i].Value = []byte(value)
			return
		}
	}
	*c.headers = append(*c.headers, segmentio.Header{Key: key, Value: []byte(value)})
}

// Keys lists every header key present.
func (c headerCarrier) Keys() []string {
	keys := make([]string, 0, len(*c.headers))
	for _, h := range *c.headers {
		keys = append(keys, h.Key)
	}
	return keys
}
