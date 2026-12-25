package kafka

import (
	"fmt"
	"time"

	ce "github.com/cloudevents/sdk-go/v2/event"

	"github.com/claudioed/node-performance/internal/adapters/kafka/cloudevents"
	"github.com/claudioed/node-performance/internal/analytics/report"
)

// projectedKinds maps the FULL CloudEvents type of each projected event
// (ADR 0014) to its report.Kind. All three published types are projected.
func projectedKinds() map[string]report.Kind {
	m := map[string]report.Kind{}
	for _, k := range report.Kinds() {
		m[cloudevents.Type(entityScorecard, string(k))] = k
	}
	return m
}

// analyticsData is the union of the payload fields the projection reads,
// hand-mirrored from apis/asyncapi.yaml (never imported from the encoder).
// Everything else is ignored by design. An absent timestamp stays zero.
type analyticsData struct {
	NodeID string `json:"nodeId"`
	Window string `json:"window"`
	Grade  string `json:"grade"`

	OnTimeHandoverRate      float64   `json:"onTimeHandoverRate"`
	LateAckRate             float64   `json:"lateAckRate"`
	RejectRate              float64   `json:"rejectRate"`
	ExpiryRate              float64   `json:"expiryRate"`
	PromiseKeptRate         float64   `json:"promiseKeptRate"`
	FeedFreshnessP95Minutes int       `json:"feedFreshnessP95Minutes"`
	Observations            int       `json:"observations"`
	ComputedAt              time.Time `json:"computedAt"`

	Tier      string    `json:"tier"`
	Eligible  bool      `json:"eligible"`
	Metric    string    `json:"metric"`
	Value     float64   `json:"value"`
	Threshold float64   `json:"threshold"`
	ChangedAt time.Time `json:"changedAt"`
}

// toEvent decodes and validates a CloudEvent of a projected kind. Every error
// is deterministic: the same bytes can never pass.
func toEvent(kind report.Kind, evt ce.Event) (report.Event, error) {
	var d analyticsData
	if err := evt.DataAs(&d); err != nil {
		return report.Event{}, fmt.Errorf("decode %s %s data: %w", kind, sanitizeLog(evt.ID()), dataError(evt.Data(), &analyticsData{}))
	}
	if want := d.NodeID + ":" + d.Window; d.NodeID == "" || evt.Subject() != want {
		return report.Event{}, fmt.Errorf("%s %s: the aggregate id %q does not match the subject %q", kind, sanitizeLog(evt.ID()), sanitizeLog(d.NodeID+":"+d.Window), sanitizeLog(evt.Subject()))
	}
	e := report.Event{Kind: kind, EventID: evt.ID(), At: evt.Time().UTC(), NodeID: d.NodeID, Window: d.Window}
	switch kind {
	case report.KindScorecardUpdated:
		e.OccurredAt = d.ComputedAt.UTC()
		e.Grade = d.Grade
		e.OnTimeHandoverRate, e.LateAckRate, e.RejectRate = d.OnTimeHandoverRate, d.LateAckRate, d.RejectRate
		e.ExpiryRate, e.PromiseKeptRate = d.ExpiryRate, d.PromiseKeptRate
		e.FeedFreshnessP95Minutes, e.Observations = d.FeedFreshnessP95Minutes, d.Observations
	case report.KindTierChanged:
		e.OccurredAt = d.ChangedAt.UTC()
		e.Tier, e.Eligible, e.Metric, e.Value, e.Threshold = d.Tier, d.Eligible, d.Metric, d.Value, d.Threshold
	default: // NodeThresholdBreached: the payload has no instant, the CloudEvents time stands in.
		e.OccurredAt = evt.Time().UTC()
		e.Metric, e.Value, e.Threshold = d.Metric, d.Value, d.Threshold
	}
	if err := e.Validate(); err != nil {
		return report.Event{}, err
	}
	return e, nil
}
