package kafka

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	kafkago "github.com/segmentio/kafka-go"

	"github.com/claudioed/node-performance/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/node-performance/internal/analytics/report"
)

// fakeProjection records the applied events; errs are returned one per Apply
// call first (nil entries succeed).
type fakeProjection struct {
	mu     sync.Mutex
	events []report.Event
	errs   []error
}

func (f *fakeProjection) Apply(_ context.Context, e report.Event) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		if err != nil {
			return false, err
		}
	}
	f.events = append(f.events, e)
	return true, nil
}

var (
	eventTime   = time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	businessAt  = time.Date(2026, 11, 3, 11, 30, 0, 0, time.UTC)
	businessRFC = "2026-11-03T11:30:00Z"
)

// ownEvent encodes one of this context's events through the shared envelope
// builder (the one the outbox encoder uses), on the given stream.
func ownEvent(t *testing.T, stream, name, subject string, data map[string]any) []byte {
	t.Helper()
	b, err := cloudevents.New(cloudevents.Spec{ID: "evt-" + name, Entity: entityScorecard, EventName: name, Subject: subject,
		Time: eventTime, Stream: stream, Version: 1, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func scorecardData(mut func(map[string]any)) map[string]any {
	d := map[string]any{"nodeId": "node-1", "window": "30d", "grade": "B", "onTimeHandoverRate": 0.962, "lateAckRate": 0.021, "rejectRate": 0.012,
		"expiryRate": 0.004, "promiseKeptRate": 0.951, "feedFreshnessP95Minutes": 38, "observations": 1874, "computedAt": businessRFC}
	if mut != nil {
		mut(d)
	}
	return d
}

func scorecardMsg(t *testing.T, mut func(map[string]any)) kafkago.Message {
	return kafkago.Message{Topic: OwnEventsTopic, Key: []byte("node-1:30d"),
		Value: ownEvent(t, cloudevents.StreamEvents, "NodeScorecardUpdated", "node-1:30d", scorecardData(mut))}
}

func analyticsConsumer(p report.Projection, dlq DeadLetterWriter, logger *slog.Logger) *AnalyticsConsumer {
	if logger == nil {
		logger = quiet()
	}
	return &AnalyticsConsumer{Projection: p, DLQ: dlq, Topics: OwnTopics(), Logger: logger}
}

func TestOwnTopicsAreTheContextsTwoTopicsAndNoOther(t *testing.T) {
	want := []string{"retailnetwork.node-performance.events", "retailnetwork.node-performance.analytics"}
	if got := OwnTopics(); !reflect.DeepEqual(got, want) {
		t.Fatalf("OwnTopics = %v, want %v", got, want)
	}
}

func TestAnalyticsConsumerProjectsTheThreeTypes(t *testing.T) {
	base := report.Event{At: eventTime, NodeID: "node-1"}
	cases := []struct {
		stream, name string
		topic        string
		data         map[string]any
		want         func(e report.Event) report.Event
	}{
		{cloudevents.StreamEvents, "NodeScorecardUpdated", OwnEventsTopic, scorecardData(nil), func(e report.Event) report.Event {
			e.Kind, e.OccurredAt, e.Window, e.Grade = report.KindScorecardUpdated, businessAt, "30d", "B"
			e.OnTimeHandoverRate, e.LateAckRate, e.RejectRate, e.ExpiryRate, e.PromiseKeptRate = 0.962, 0.021, 0.012, 0.004, 0.951
			e.FeedFreshnessP95Minutes, e.Observations = 38, 1874
			return e
		}},
		{cloudevents.StreamEvents, "NodeTierEligibilityChanged", OwnEventsTopic, map[string]any{"nodeId": "node-1", "tier": "SAME_DAY", "eligible": false,
			"metric": "onTimeHandoverRate", "value": 0.88, "threshold": 0.9, "window": "7d", "changedAt": businessRFC}, func(e report.Event) report.Event {
			e.Kind, e.OccurredAt, e.Window, e.Tier, e.Eligible, e.Metric, e.Value, e.Threshold = report.KindTierChanged, businessAt, "7d", "SAME_DAY", false, "onTimeHandoverRate", 0.88, 0.9
			return e
		}},
		{cloudevents.StreamAnalytics, "NodeThresholdBreached", OwnAnalyticsTopic, map[string]any{"nodeId": "node-1", "metric": "rejectRate", "value": 0.08,
			"threshold": 0.05, "window": "7d"}, func(e report.Event) report.Event {
			e.Kind, e.OccurredAt, e.Window, e.Metric, e.Value, e.Threshold = report.KindThresholdBreached, eventTime, "7d", "rejectRate", 0.08, 0.05
			return e
		}},
	}
	for _, c := range cases {
		subject := "node-1:" + fmt.Sprint(c.data["window"])
		p, dlq := &fakeProjection{}, &fakeDLQ{}
		msg := kafkago.Message{Topic: c.topic, Value: ownEvent(t, c.stream, c.name, subject, c.data)}
		if err := analyticsConsumer(p, dlq, nil).HandleMessage(context.Background(), msg); err != nil || len(dlq.got) != 0 || len(p.events) != 1 {
			t.Fatalf("%s: err=%v dlq=%d applied=%d", c.name, err, len(dlq.got), len(p.events))
		}
		want := c.want(base)
		want.EventID = "evt-" + c.name
		if !reflect.DeepEqual(p.events[0], want) {
			t.Errorf("%s projected %+v\nwant %+v", c.name, p.events[0], want)
		}
	}
}

// Tolerant decoding: unknown fields are ignored and never reach the model.
func TestAnalyticsConsumerIgnoresUnknownFields(t *testing.T) {
	p := &fakeProjection{}
	msg := scorecardMsg(t, func(d map[string]any) { d["vendorName"] = "secret-vendor"; d["note"] = "free text" })
	if err := analyticsConsumer(p, &fakeDLQ{}, nil).HandleMessage(context.Background(), msg); err != nil || len(p.events) != 1 {
		t.Fatalf("err=%v applied=%d", err, len(p.events))
	}
	if dump := fmt.Sprintf("%+v", p.events); strings.Contains(dump, "secret") || strings.Contains(dump, "free text") {
		t.Fatalf("a projected event leaks payload content: %s", dump)
	}
}

func TestAnalyticsConsumerDeadLettersPoisonOnceToTheTopicOfOrigin(t *testing.T) {
	cases := []struct {
		name string
		msg  func(t *testing.T) kafkago.Message
		errs []error
	}{
		{"undecodable timestamp", func(t *testing.T) kafkago.Message {
			return scorecardMsg(t, func(d map[string]any) { d["computedAt"] = "yesterday" })
		}, nil},
		{"a fractional freshness", func(t *testing.T) kafkago.Message {
			return scorecardMsg(t, func(d map[string]any) { d["feedFreshnessP95Minutes"] = 1.5 })
		}, nil},
		{"a string rate", func(t *testing.T) kafkago.Message {
			return scorecardMsg(t, func(d map[string]any) { d["rejectRate"] = "high" })
		}, nil},
		{"subject is not nodeId:window", func(t *testing.T) kafkago.Message {
			m := scorecardMsg(t, nil)
			m.Value = ownEvent(t, cloudevents.StreamEvents, "NodeScorecardUpdated", "node-9:30d", scorecardData(nil))
			return m
		}, nil},
		{"subject without the window", func(t *testing.T) kafkago.Message {
			m := scorecardMsg(t, nil)
			m.Value = ownEvent(t, cloudevents.StreamEvents, "NodeScorecardUpdated", "node-1", scorecardData(nil))
			return m
		}, nil},
		{"no node id", func(t *testing.T) kafkago.Message {
			return scorecardMsg(t, func(d map[string]any) { delete(d, "nodeId") })
		}, nil},
		{"an unknown window", func(t *testing.T) kafkago.Message {
			return scorecardMsg(t, func(d map[string]any) { d["window"] = "90d" })
		}, nil},
		{"a rate above one", func(t *testing.T) kafkago.Message {
			return scorecardMsg(t, func(d map[string]any) { d["lateAckRate"] = 1.5 })
		}, nil},
		{"no business instant", func(t *testing.T) kafkago.Message {
			return scorecardMsg(t, func(d map[string]any) { delete(d, "computedAt") })
		}, nil},
		{"the store rejects it", func(t *testing.T) kafkago.Message { return scorecardMsg(t, nil) }, []error{fmt.Errorf("%w: check violation", report.ErrRejected)}},
	}
	for _, c := range cases {
		p, dlq := &fakeProjection{errs: c.errs}, &fakeDLQ{}
		msg := c.msg(t)
		msg.Partition, msg.Offset = 2, 7
		if err := analyticsConsumer(p, dlq, nil).HandleMessage(context.Background(), msg); err != nil {
			t.Fatalf("%s: poison must be dead-lettered and committed past, got %v", c.name, err)
		}
		if len(dlq.got) != 1 || len(p.events) != 0 {
			t.Fatalf("%s: dlq=%d applied=%d, want exactly one dead letter", c.name, len(dlq.got), len(p.events))
		}
		d := dlq.got[0]
		if d.Topic != OwnEventsTopic+DLQSuffix || !bytes.Equal(d.Value, msg.Value) || string(d.Key) != "node-1:30d" || dlqHeader(d, "x-dlq-source-topic") != OwnEventsTopic {
			t.Errorf("%s: dead letter = topic %s key %s headers %v", c.name, d.Topic, d.Key, d.Headers)
		}
		if dlqHeader(d, "x-dlq-error") == "" {
			t.Errorf("%s: the dead letter must carry the cause", c.name)
		}
	}
}

func TestAnalyticsConsumerDeadLettersAnAnalyticsPoisonToTheAnalyticsDLQ(t *testing.T) {
	dlq := &fakeDLQ{}
	msg := kafkago.Message{Topic: OwnAnalyticsTopic, Value: ownEvent(t, cloudevents.StreamAnalytics, "NodeThresholdBreached", "node-1:7d",
		map[string]any{"nodeId": "node-1", "metric": "rejectRate", "value": -1, "threshold": 0.05, "window": "7d"})}
	if err := analyticsConsumer(&fakeProjection{}, dlq, nil).HandleMessage(context.Background(), msg); err != nil || len(dlq.got) != 1 {
		t.Fatalf("err=%v dlq=%d", err, len(dlq.got))
	}
	if dlq.got[0].Topic != "retailnetwork.node-performance.analytics.dlq" {
		t.Fatalf("dead letter topic = %s", dlq.got[0].Topic)
	}
}

func TestAnalyticsConsumerDeadLettersToTheFirstTopicWhenTheMessageNamesNone(t *testing.T) {
	dlq := &fakeDLQ{}
	msg := scorecardMsg(t, func(d map[string]any) { delete(d, "nodeId") })
	msg.Topic = ""
	if err := analyticsConsumer(&fakeProjection{}, dlq, nil).HandleMessage(context.Background(), msg); err != nil || len(dlq.got) != 1 || dlq.got[0].Topic != OwnEventsTopic+DLQSuffix {
		t.Fatalf("err=%v dead letters=%+v", err, dlq.got)
	}
}

func dlqHeader(m kafkago.Message, key string) string {
	for _, h := range m.Headers {
		if h.Key == key {
			return string(h.Value)
		}
	}
	return ""
}

func TestAnalyticsConsumerTransientFailureIsReturnedNotDeadLettered(t *testing.T) {
	p, dlq := &fakeProjection{errs: []error{errors.New("connection refused")}}, &fakeDLQ{}
	if err := analyticsConsumer(p, dlq, nil).HandleMessage(context.Background(), scorecardMsg(t, nil)); err == nil {
		t.Fatal("a transient failure must be returned for the loop to retry")
	}
	if len(dlq.got) != 0 {
		t.Fatal("a transient failure must never be dead-lettered")
	}
}

func TestAnalyticsConsumerFailedDeadLetterIsRetried(t *testing.T) {
	msg := scorecardMsg(t, func(d map[string]any) { delete(d, "nodeId") })
	dlq := &fakeDLQ{errs: []error{errors.New("broker down")}}
	err := analyticsConsumer(&fakeProjection{}, dlq, nil).HandleMessage(context.Background(), msg)
	if err == nil || !strings.Contains(err.Error(), OwnEventsTopic+DLQSuffix) {
		t.Fatalf("a failed dead-letter write must be returned (so the message is retried), got %v", err)
	}
}

func TestAnalyticsConsumerRunRetriesTransientFailuresForever(t *testing.T) {
	down := errors.New("down")
	p, dlq := &fakeProjection{errs: []error{down, down, down, down, down, down, nil}}, &fakeDLQ{}
	c := analyticsConsumer(p, dlq, nil)
	msg := scorecardMsg(t, nil)
	msg.Offset = 1
	reader := &fakeReader{msgs: []kafkago.Message{msg}, end: context.Canceled}
	ns := &noSleep{}
	c.Reader, c.sleep = reader, ns.sleep
	c.Retry = RetryPolicy{Initial: time.Millisecond, Max: 4 * time.Millisecond}
	if err := c.Run(context.Background()); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	if len(p.events) != 1 || len(dlq.got) != 0 || len(reader.committed) != 1 {
		t.Fatalf("applied=%d dlq=%d committed=%d: six transient failures must be retried, never dead-lettered", len(p.events), len(dlq.got), len(reader.committed))
	}
	want := []time.Duration{time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond, 4 * time.Millisecond, 4 * time.Millisecond, 4 * time.Millisecond}
	if !reflect.DeepEqual(ns.delays, want) {
		t.Fatalf("backoff = %v, want the capped sequence %v", ns.delays, want)
	}
}

func TestAnalyticsConsumerCloseReleasesTheReaderAndTheDeadLetterWriter(t *testing.T) {
	reader, dlq := &fakeReader{}, &fakeDLQ{}
	c := analyticsConsumer(&fakeProjection{}, dlq, nil)
	c.Reader = reader
	if err := c.Close(); err != nil || !reader.closed || !dlq.closed {
		t.Fatalf("err=%v reader closed=%v dlq closed=%v", err, reader.closed, dlq.closed)
	}
}

func TestNewAnalyticsConsumerReadsBothTopicsUnderOneGroupAndNeverDials(t *testing.T) {
	c := NewAnalyticsConsumer([]string{"localhost:1"}, "grp", &fakeProjection{}, nil)
	defer func() { _ = c.Close() }()
	if !reflect.DeepEqual(c.Topics, OwnTopics()) || c.Reader != nil || c.lazy.built != nil || c.DLQ == nil {
		t.Fatalf("consumer = %+v (a reader built here would join the group before the topic wait)", c)
	}
	if !reflect.DeepEqual(c.wait.topics, OwnTopics()) || !reflect.DeepEqual(c.lazy.cfg.GroupTopics, OwnTopics()) || c.lazy.cfg.GroupID != "grp" {
		t.Fatalf("wait topics %v, lazy config %+v: want both own topics under grp", c.wait.topics, c.lazy.cfg)
	}
	cfg := analyticsReaderConfig([]string{"b:9092"}, "grp")
	if cfg.GroupID != "grp" || cfg.Topic != "" || !reflect.DeepEqual(cfg.GroupTopics, OwnTopics()) || cfg.CommitInterval != 0 {
		t.Fatalf("reader config = %+v", cfg)
	}
}

func TestAnalyticsDLQWriterBoundsItsIO(t *testing.T) {
	w, ok := newAnalyticsDLQWriter([]string{"b:9092"}).(*kafkago.Writer)
	if !ok || w.WriteTimeout != dlqWriteTimeout || w.ReadTimeout != dlqWriteTimeout || w.RequiredAcks != kafkago.RequireAll || w.Topic != "" || !w.AllowAutoTopicCreation {
		t.Fatalf("writer = %+v", w)
	}
}

// warnCounter counts the WARN records and keeps the last one's attributes.
type warnCounter struct {
	mu    sync.Mutex
	warns int
	last  map[string]any
}

func (w *warnCounter) Enabled(context.Context, slog.Level) bool { return true }

func (w *warnCounter) Handle(_ context.Context, r slog.Record) error {
	if r.Level != slog.LevelWarn {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.warns++
	w.last = map[string]any{}
	r.Attrs(func(a slog.Attr) bool { w.last[a.Key] = a.Value.Any(); return true })
	return nil
}

func (w *warnCounter) WithAttrs([]slog.Attr) slog.Handler { return w }
func (w *warnCounter) WithGroup(string) slog.Handler      { return w }

func TestAnalyticsConsumerSkipsNonCloudEventsAndUnknownTypesWithASampledWarn(t *testing.T) {
	warns := &warnCounter{}
	p, dlq := &fakeProjection{}, &fakeDLQ{}
	c := analyticsConsumer(p, dlq, slog.New(warns))
	clock := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	c.Now = func() time.Time { return clock }
	skip := []kafkago.Message{
		{Value: []byte(`{"event_id":"e-1","event_type":"NodeScorecardUpdated"}`)},
		{Value: []byte("not json")},
		{Value: ownEvent(t, cloudevents.StreamEvents, "NodeRetired", "node-1:30d", map[string]any{"nodeId": "node-1"})},
	}
	for _, m := range skip {
		if err := c.HandleMessage(context.Background(), m); err != nil {
			t.Fatalf("a skipped message must be committed past, got %v", err)
		}
	}
	if warns.warns != 1 {
		t.Fatalf("warns = %d, want 1 (sampled)", warns.warns)
	}
	clock = clock.Add(59 * time.Second)
	_ = c.HandleMessage(context.Background(), skip[0])
	if warns.warns != 1 {
		t.Fatalf("a skip inside the interval must stay silent, warns = %d", warns.warns)
	}
	clock = clock.Add(2 * time.Second)
	_ = c.HandleMessage(context.Background(), skip[0])
	if warns.warns != 2 || warns.last["suppressed_since_last_warning"] != int64(3) {
		t.Fatalf("after the interval one more WARN with the suppressed count: warns=%d last=%v", warns.warns, warns.last)
	}
	if len(p.events) != 0 || len(dlq.got) != 0 {
		t.Fatalf("a skip projects and dead-letters nothing: applied=%d dlq=%d", len(p.events), len(dlq.got))
	}
}

func TestSkippedWarnCarriesNoPayloadAndNoLineBreaks(t *testing.T) {
	warns := &warnCounter{}
	c := analyticsConsumer(&fakeProjection{}, &fakeDLQ{}, slog.New(warns))
	_ = c.HandleMessage(context.Background(), kafkago.Message{Topic: OwnEventsTopic, Partition: 1, Offset: 9, Value: []byte("bad\nline\rbreak")})
	if warns.warns != 1 {
		t.Fatalf("warns = %d", warns.warns)
	}
	if s, _ := warns.last["error"].(string); strings.ContainsAny(s, "\r\n") || warns.last["topic"] != OwnEventsTopic || warns.last["offset"] != int64(9) {
		t.Fatalf("warn attributes = %v", warns.last)
	}
	if _, leaked := warns.last["value"]; leaked {
		t.Fatal("the warning must not carry the message value")
	}
}
