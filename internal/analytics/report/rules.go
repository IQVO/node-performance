package report

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

// The vocabularies and rules of ADR 0014. They are functions, not package
// variables or constants, so the vocabularies cannot be mutated by a caller and
// mutation testing reaches them.

// UnrecognisedValue is what a code outside its vocabulary is stored as: the
// read side keeps a bounded, code-only vocabulary, so a value added later is
// counted, never dropped and never stored verbatim.
func UnrecognisedValue() string { return "UNRECOGNISED" }

// Windows is the scorecard window enum of the asyncapi.
func Windows() []string { return []string{"7d", "30d"} }

// ValidWindow reports whether w is a scorecard window.
func ValidWindow(w string) bool { return slices.Contains(Windows(), w) }

// Grades is the scorecard grade enum of the asyncapi (PROVISIONAL below the
// observation minimum).
func Grades() []string { return []string{"A", "B", "C", "D", "PROVISIONAL"} }

// Tiers is the fast-tier enum of NodeTierEligibilityChanged.
func Tiers() []string { return []string{"SAME_DAY", "NEXT_DAY"} }

// Metrics is the metric enum of NodeThresholdBreached.
func Metrics() []string {
	return []string{"onTimeHandoverRate", "lateAckRate", "rejectRate", "expiryRate", "promiseKeptRate", "feedFreshnessP95Minutes"}
}

// MaxTopNodes bounds the per-node breakdown of one breach row: at most this
// many nodes are listed, the rest is folded into one remainder count.
func MaxTopNodes() int { return 5 }

func normalize(v string, vocabulary []string) string {
	if slices.Contains(vocabulary, v) {
		return v
	}
	return UnrecognisedValue()
}

// NormalizeGrade is grade when it is in Grades, else UnrecognisedValue.
func NormalizeGrade(grade string) string { return normalize(grade, Grades()) }

// NormalizeTier is tier when it is in Tiers, else UnrecognisedValue.
func NormalizeTier(tier string) string { return normalize(tier, Tiers()) }

// NormalizeMetric is metric when it is in Metrics, else UnrecognisedValue.
func NormalizeMetric(metric string) string { return normalize(metric, Metrics()) }

// knownWindow names the window check in the error text.
const knownWindow = "a known window"

// maxIDLength is the bound of a node id (apis/openapi.yaml NodeId).
const maxIDLength = 128

// ErrInvalidEvent marks a fact that can never be projected: a required field is
// missing or out of range. It is deterministic, so the projector dead-letters it.
var ErrInvalidEvent = errors.New("report: invalid analytics event")

// Validate checks the fields every fact needs and the fields its Kind needs.
func (e Event) Validate() error {
	missing := firstMissing(
		required{"id", e.EventID != ""},
		required{"time", !e.At.IsZero()},
		required{"node_id", e.NodeID != "" && len(e.NodeID) <= maxIDLength},
		required{"the business instant", !e.OccurredAt.IsZero()},
	)
	if missing == "" {
		missing = e.kindMissing()
	}
	if missing != "" {
		return fmt.Errorf("%w: %s %s: %s is required", ErrInvalidEvent, e.Kind, e.EventID, missing)
	}
	return nil
}

// rate reports whether v is a finite share in [0, 1].
func rate(v float64) bool { return !math.IsNaN(v) && v >= 0 && v <= 1 }

// measure reports whether v is a finite, non-negative figure.
func measure(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 }

// kindMissing names the first missing or inconsistent field of the Kind's own
// payload, or rejects a Kind the projection does not know.
func (e Event) kindMissing() string {
	switch e.Kind {
	case KindScorecardUpdated:
		return firstMissing(
			required{knownWindow, ValidWindow(e.Window)},
			required{"grade", e.Grade != ""},
			required{"onTimeHandoverRate in [0,1]", rate(e.OnTimeHandoverRate)},
			required{"lateAckRate in [0,1]", rate(e.LateAckRate)},
			required{"rejectRate in [0,1]", rate(e.RejectRate)},
			required{"expiryRate in [0,1]", rate(e.ExpiryRate)},
			required{"promiseKeptRate in [0,1]", rate(e.PromiseKeptRate)},
			required{"feedFreshnessP95Minutes", e.FeedFreshnessP95Minutes >= 0},
			required{"observations", e.Observations >= 0},
		)
	case KindTierChanged:
		return firstMissing(
			required{knownWindow, ValidWindow(e.Window)},
			required{"tier", e.Tier != ""},
			required{"metric", e.Metric != ""},
			required{"value", measure(e.Value)},
			required{"threshold", measure(e.Threshold)},
		)
	case KindThresholdBreached:
		return firstMissing(
			required{knownWindow, ValidWindow(e.Window)},
			required{"metric", e.Metric != ""},
			required{"value", measure(e.Value)},
			required{"threshold", measure(e.Threshold)},
		)
	default:
		return "a known kind"
	}
}

// required is one field check: name and whether it is present.
type required struct {
	name    string
	present bool
}

// firstMissing names the first absent field, or "" when every one is present.
func firstMissing(fields ...required) string {
	for _, f := range fields {
		if !f.present {
			return f.name
		}
	}
	return ""
}
