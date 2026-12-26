package kafka

// The analytics projector's consumer (ADR 0014): it reads this context's OWN
// two topics under one fixed, env-supplied consumer group and folds the three
// published facts into the analytical model through report.Projection. It
// runs the at-least-once loop (kafka.go) under this delivery policy:
//
//   - not a CloudEvents 1.0 message, or a CloudEvent of a type the projection
//     does not project: skipped and committed past, with a sampled WARN;
//   - a projected type whose payload can never be projected (undecodable, the
//     subject is not `<nodeId>:<window>`, a required field missing or out of
//     range) or that the store deterministically rejects (report.ErrRejected:
//     Postgres class 22 or 23): dead-lettered at once to "<topic>.dlq" of the
//     topic it came from, then committed past;
//   - any other failure is transient: the SAME message is retried forever with
//     capped exponential backoff and never dead-lettered, because a database
//     outage must not turn into silently missing analytics.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	kafkago "github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/claudioed/node-performance/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/node-performance/internal/analytics/report"

	"github.com/claudioed/node-performance/internal/errdesc"
)

const (
	// OwnEventsTopic and OwnAnalyticsTopic are this context's two published
	// topics, the projector's only sources (never a sibling's topic).
	OwnEventsTopic    = "retailnetwork.node-performance.events"
	OwnAnalyticsTopic = "retailnetwork.node-performance.analytics"

	entityScorecard = "scorecard"

	// dlqWriteTimeout bounds the analytics dead-letter writer's I/O.
	dlqWriteTimeout = 10 * time.Second
)

// OwnTopics lists the topics the projector reads: one consumer, one group.
func OwnTopics() []string { return []string{OwnEventsTopic, OwnAnalyticsTopic} }

// skipWarnEvery bounds the WARN lines for skipped messages: the first skip is
// logged, then at most one line per interval carrying the number suppressed.
func skipWarnEvery() time.Duration { return time.Minute }

// AnalyticsConsumer is the projector's consumer; see the file comment for the
// outcome of each message.
type AnalyticsConsumer struct {
	// Reader, when set, is used as-is (unit tests inject one); nil means Run
	// builds the real reader, after the wait for BOTH topics (ADR 0016).
	Reader     Reader
	Projection report.Projection
	DLQ        DeadLetterWriter
	Topics     []string
	Logger     *slog.Logger
	Retry      RetryPolicy
	// Now is the clock of the skip-warning sampler (time.Now when nil).
	Now func() time.Time

	skipMu sync.Mutex
	skips  *skipSampler
	sleep  sleepFunc // test hook; nil => real, ctx-cancellable sleep

	lazy lazyReader // builds the real reader after the wait
	wait topicWait  // ADR 0016: no group join before the topics exist
}

// analyticsReaderConfig reads both own topics under one group (GroupTopics, so
// Topic stays empty). CommitInterval stays unset: commits are synchronous.
func analyticsReaderConfig(brokers []string, groupID string) kafkago.ReaderConfig {
	return kafkago.ReaderConfig{Brokers: brokers, GroupTopics: OwnTopics(), GroupID: groupID}
}

// newAnalyticsDLQWriter is the dead-letter writer with bounded I/O (the fleet
// arch sensor TestKafkaWritersSetTimeouts). No fixed Topic: every dead letter
// names its own.
func newAnalyticsDLQWriter(brokers []string) DeadLetterWriter {
	return &kafkago.Writer{
		Addr:                   kafkago.TCP(brokers...),
		Balancer:               &kafkago.Hash{},
		RequiredAcks:           kafkago.RequireAll,
		BatchTimeout:           10 * time.Millisecond,
		WriteTimeout:           dlqWriteTimeout,
		ReadTimeout:            dlqWriteTimeout,
		AllowAutoTopicCreation: true,
	}
}

// NewAnalyticsConsumer constructs the consumer under groupID (an env-configured
// value from the composition root, never a literal). Nothing dials Kafka and no
// group joins here: the reader is built by Run once both topics exist
// (ADR 0016).
func NewAnalyticsConsumer(brokers []string, groupID string, projection report.Projection, logger *slog.Logger) *AnalyticsConsumer {
	return &AnalyticsConsumer{
		lazy:       lazyReader{cfg: analyticsReaderConfig(brokers, groupID)},
		wait:       newTopicWait(brokers, OwnTopics(), logger),
		Projection: projection,
		DLQ:        newAnalyticsDLQWriter(brokers),
		Topics:     OwnTopics(),
		Logger:     defaultLogger(logger),
	}
}

// reader returns the reader in use: the injected one, else the one Run built
// (nil before Run).
func (c *AnalyticsConsumer) reader() Reader {
	if c.Reader != nil {
		return c.Reader
	}
	return c.lazy.get()
}

// Run first waits for BOTH own topics to exist (ADR 0016) and only then builds
// the reader and joins the group; a cancellation during the wait returns the
// context error, like a cancellation of the loop. It consumes until ctx is
// cancelled or the reader fails. A transient failure is retried without a
// bound (maxAttempts is left at zero on purpose).
func (c *AnalyticsConsumer) Run(ctx context.Context) error {
	if err := c.wait.await(ctx); err != nil {
		return err
	}
	reader := c.Reader
	if reader == nil {
		reader = c.lazy.open()
	}
	loop := consumeLoop{
		reader: reader,
		handle: c.handleTraced,
		logger: defaultLogger(c.Logger),
		name:   "analytics consumer",
		retry:  c.Retry,
		sleep:  c.sleep,
	}
	return loop.run(ctx)
}

// handleTraced runs one attempt inside a consumer span named "<topic> process".
func (c *AnalyticsConsumer) handleTraced(ctx context.Context, msg kafkago.Message) error {
	topic := c.sourceTopic(msg)
	ctx = otel.GetTextMapPropagator().Extract(ctx, headerCarrier{headers: msg.Headers})
	ctx, span := otel.Tracer(consumerTracerName).Start(ctx, topic+" process",
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(semconv.MessagingSystemKafka, semconv.MessagingDestinationName(topic), semconv.MessagingOperationName("process")))
	defer span.End()
	err := c.HandleMessage(ctx, msg)
	if err != nil {
		desc := errdesc.Safe(err)
		span.RecordError(errors.New(desc))
		span.SetStatus(codes.Error, desc)
		return spanError{error: err, sc: span.SpanContext()}
	}
	return nil
}

func (c *AnalyticsConsumer) sourceTopic(msg kafkago.Message) string {
	if msg.Topic != "" {
		return msg.Topic
	}
	if len(c.Topics) > 0 {
		return c.Topics[0]
	}
	return OwnEventsTopic
}

// Close releases the reader (the injected one, or the one Run built; none
// before Run is a no-op) and the dead-letter writer.
func (c *AnalyticsConsumer) Close() error {
	var err error
	if r := c.reader(); r != nil {
		err = r.Close()
	}
	if c.DLQ != nil {
		err = errors.Join(err, c.DLQ.Close())
	}
	return err
}

// HandleMessage processes one message. A non-nil error is always transient
// (including a failed dead-letter write): the loop retries the message.
func (c *AnalyticsConsumer) HandleMessage(ctx context.Context, msg kafkago.Message) error {
	evt, err := cloudevents.Decode(msg.Value)
	if err != nil {
		c.skipped(ctx, msg, errors.New("not a valid CloudEvent: "+describeDecodeError(err)))
		return nil
	}
	kind, projected := projectedKinds()[evt.Type()]
	if !projected {
		c.skipped(ctx, msg, fmt.Errorf("unknown CloudEvents type %q", sanitizeLog(evt.Type())))
		return nil
	}
	event, err := toEvent(kind, evt)
	if err != nil {
		//dlq:deterministic toEvent is a pure decode+validation of the event bytes (DataAs, subject and required-field checks; no ctx, no I/O), so cancellation cannot produce this error and the same bytes always fail
		return c.deadLetter(ctx, msg, err)
	}
	if _, err := c.Projection.Apply(ctx, event); err != nil {
		if errors.Is(err, report.ErrRejected) {
			//dlq:deterministic only report.ErrRejected reaches here (validation, SQLSTATE class 22/23); every other Apply error, cancellation included, is returned below as transient
			return c.deadLetter(ctx, msg, err)
		}
		return fmt.Errorf("analytics: project %s %s: %w", kind, sanitizeLog(evt.ID()), err)
	}
	return nil
}

// skipped logs a skipped message, sampled.
func (c *AnalyticsConsumer) skipped(ctx context.Context, msg kafkago.Message, cause error) {
	c.skipMu.Lock()
	if c.skips == nil {
		now := c.Now
		if now == nil {
			now = time.Now
		}
		c.skips = &skipSampler{every: skipWarnEvery(), now: now}
	}
	c.skipMu.Unlock()
	if emit, suppressed := c.skips.allow(); emit {
		defaultLogger(c.Logger).WarnContext(ctx, "analytics: skipping a message that is not a projected CloudEvent "+
			"(further skips are counted, not logged, until the next interval)",
			"error", sanitizeErr(cause), "topic", msg.Topic, "partition", msg.Partition, "offset", msg.Offset,
			"suppressed_since_last_warning", suppressed)
	}
}

// deadLetter publishes the raw message to "<topic>.dlq" with x-dlq-* headers,
// then lets the loop commit past it. A DLQ write failure is returned
// (transient), so a poison message is never lost.
func (c *AnalyticsConsumer) deadLetter(ctx context.Context, msg kafkago.Message, cause error) error {
	dlqTopic := c.sourceTopic(msg) + DLQSuffix
	defaultLogger(c.Logger).ErrorContext(ctx, "analytics: dead-lettering a message that can never be projected",
		"error", sanitizeErr(cause), "dlq_topic", dlqTopic, "partition", msg.Partition, "offset", msg.Offset)
	if err := publishDeadLetter(ctx, c.DLQ, dlqTopic, msg, cause); err != nil {
		return fmt.Errorf("analytics: publish to dead-letter topic %s: %w", dlqTopic, err)
	}
	return nil
}

// skipSampler lets the first call through, then at most one per interval,
// reporting how many were suppressed in between.
type skipSampler struct {
	mu         sync.Mutex
	every      time.Duration
	now        func() time.Time
	last       time.Time
	suppressed int64
}

func (s *skipSampler) allow() (emit bool, suppressed int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if s.last.IsZero() || now.Sub(s.last) >= s.every {
		suppressed, s.suppressed, s.last = s.suppressed, 0, now
		return true, suppressed
	}
	s.suppressed++
	return false, 0
}
