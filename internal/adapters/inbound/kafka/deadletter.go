package kafka

import (
	"context"
	"errors"
	"strconv"
	"time"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/node-performance/internal/errdesc"
)

// DLQSuffix is appended to a consumed topic to name its dead-letter topic
// (retailnetwork.delivery-promise.events.dlq).
const DLQSuffix = ".dlq"

// DeadLetterWriter is the subset of *kafkago.Writer a dead-lettering consumer
// needs, so unit tests never need a broker.
type DeadLetterWriter interface {
	WriteMessages(ctx context.Context, msgs ...kafkago.Message) error
	Close() error
}

// Bounded retry while an auto-created DLQ topic has no leader yet.
const (
	dlqTopicReadyAttempts = 40
	dlqTopicReadyBackoff  = 250 * time.Millisecond
)

// writeDLQ publishes msg, retrying (bounded) while the auto-created DLQ topic
// has no leader yet. Any other error, or exhausting the budget, is returned.
func writeDLQ(ctx context.Context, w DeadLetterWriter, msg kafkago.Message, backoff time.Duration) error {
	var err error
	for attempt := 0; attempt < dlqTopicReadyAttempts; attempt++ {
		if err = w.WriteMessages(ctx, msg); err == nil || !isTopicNotReady(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return errors.Join(err, ctx.Err())
		case <-time.After(backoff):
		}
	}
	return err
}

// isTopicNotReady reports whether err only says the topic (or its leader) does
// not exist yet: the transient state right after auto-creation.
func isTopicNotReady(err error) bool {
	var werrs kafkago.WriteErrors
	if errors.As(err, &werrs) {
		for _, e := range werrs {
			if e != nil && !isTopicNotReady(e) {
				return false
			}
		}
		return werrs.Count() > 0
	}
	return errors.Is(err, kafkago.UnknownTopicOrPartition) || errors.Is(err, kafkago.LeaderNotAvailable)
}

// maxHandlerAttempts bounds the in-loop retry of a transient failure (1 initial
// attempt plus 4 retries) before the message is dead-lettered.
const maxHandlerAttempts = 5

// newDLQWriter builds the dead-letter writer of a consumer. It has NO fixed
// Topic: publishDeadLetter names "<topic>.dlq" on every message (kafka-go
// refuses a Topic set on both the Writer and the Message). Settings follow the
// outbox relay sink: Hash balancer on the key, RequireAll acks, auto topic
// creation and a short BatchTimeout.
func newDLQWriter(brokers []string) DeadLetterWriter {
	return &kafkago.Writer{
		Addr:                   kafkago.TCP(brokers...),
		Balancer:               &kafkago.Hash{},
		RequiredAcks:           kafkago.RequireAll,
		BatchTimeout:           10 * time.Millisecond,
		AllowAutoTopicCreation: true,
	}
}

// publishDeadLetter publishes msg (its original key/value/headers, plus
// x-dlq-source-topic/-partition/-offset, x-dlq-error and x-dlq-failed-at) to
// dlqTopic via w.
func publishDeadLetter(ctx context.Context, w DeadLetterWriter, dlqTopic string, msg kafkago.Message, cause error) error {
	headers := append([]kafkago.Header{}, msg.Headers...)
	headers = append(headers,
		kafkago.Header{Key: "x-dlq-source-topic", Value: []byte(msg.Topic)},
		kafkago.Header{Key: "x-dlq-source-partition", Value: []byte(strconv.Itoa(msg.Partition))},
		kafkago.Header{Key: "x-dlq-source-offset", Value: []byte(strconv.FormatInt(msg.Offset, 10))},
		kafkago.Header{Key: "x-dlq-error", Value: []byte(errdesc.Safe(cause))},
		kafkago.Header{Key: "x-dlq-failed-at", Value: []byte(time.Now().UTC().Format(time.RFC3339))},
	)
	// The dead letter is a published message too: it gets its own producer span
	// (a child of the failed consume span) and carries that span's context in
	// place of the original traceparent.
	ctx, span := otel.Tracer(consumerTracerName).Start(ctx, dlqTopic+" publish",
		trace.WithSpanKind(trace.SpanKindProducer),
		trace.WithAttributes(semconv.MessagingSystemKafka, semconv.MessagingDestinationName(dlqTopic), semconv.MessagingOperationName("publish")))
	defer span.End()
	otel.GetTextMapPropagator().Inject(ctx, dlqCarrier{headers: &headers})
	err := writeDLQ(ctx, w, kafkago.Message{Topic: dlqTopic, Key: msg.Key, Value: msg.Value, Headers: headers}, dlqTopicReadyBackoff)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "publish failed")
	}
	return err
}

// dlqCarrier writes the trace context into a dead letter's own header slice,
// replacing the values copied from the original message.
type dlqCarrier struct{ headers *[]kafkago.Header }

// Get returns the value of the first header with the given key, or "".
func (c dlqCarrier) Get(key string) string { return headerCarrier{headers: *c.headers}.Get(key) }

// Keys lists every header key present.
func (c dlqCarrier) Keys() []string { return headerCarrier{headers: *c.headers}.Keys() }

// Set replaces the first header with the given key, or appends one.
func (c dlqCarrier) Set(key, value string) {
	for i := range *c.headers {
		if (*c.headers)[i].Key == key {
			(*c.headers)[i].Value = []byte(value)
			return
		}
	}
	*c.headers = append(*c.headers, kafkago.Header{Key: key, Value: []byte(value)})
}
