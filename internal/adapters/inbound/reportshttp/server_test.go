package reportshttp_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/claudioed/node-performance/internal/adapters/inbound/reportshttp"
	"github.com/claudioed/node-performance/internal/analytics/report"
)

// fakeReader answers fixed aggregates, records the queries it was asked for
// and fails the read named in failOn.
type fakeReader struct {
	days    []report.ScorecardDay
	flips   []report.TierDay
	tierNow []report.TierNow
	known   int
	breach  []report.BreachDay
	last    *time.Time
	err     error
	failOn  string // "" = every read fails with err when err is set

	askedScorecard report.ScorecardQuery
	askedTier      report.TierQuery
	askedBreach    report.BreachQuery
	askedNode      string
}

func (f *fakeReader) fail(read string) error {
	if f.err != nil && (f.failOn == "" || f.failOn == read) {
		return f.err
	}
	return nil
}

func (f *fakeReader) ScorecardDays(_ context.Context, q report.ScorecardQuery) ([]report.ScorecardDay, error) {
	f.askedScorecard = q
	return f.days, f.fail("scorecards")
}

func (f *fakeReader) TierFlips(_ context.Context, q report.TierQuery) ([]report.TierDay, error) {
	f.askedTier = q
	return f.flips, f.fail("flips")
}

func (f *fakeReader) TierNow(_ context.Context, node string) ([]report.TierNow, error) {
	f.askedNode = node
	return f.tierNow, f.fail("tiernow")
}

func (f *fakeReader) KnownNodes(context.Context, string) (int, error) {
	return f.known, f.fail("known")
}

func (f *fakeReader) Breaches(_ context.Context, q report.BreachQuery) ([]report.BreachDay, error) {
	f.askedBreach = q
	return f.breach, f.fail("breaches")
}

func (f *fakeReader) LastEventAt(context.Context) (*time.Time, error) { return f.last, f.fail("last") }

type fakePing struct{ err error }

func (p fakePing) Ping(context.Context) error { return p.err }

var (
	now  = time.Date(2026, 11, 8, 18, 30, 0, 0, time.UTC)
	nov3 = time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)
	nov2 = time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
)

func serve(t *testing.T, s *reportshttp.Server, method, target string) (int, string, map[string]any) {
	t.Helper()
	if s.Now == nil {
		s.Now = func() time.Time { return now }
	}
	h := reportshttp.NewRouter(s, slog.New(slog.NewTextHandler(io.Discard, nil)), "")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), method, target, nil))
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s %s: body %q is not JSON: %v", method, target, rec.Body.String(), err)
	}
	return rec.Code, rec.Header().Get("Content-Type"), body
}

func day(d time.Time, node, window, grade string, reject float64, updates int) report.ScorecardDay {
	return report.ScorecardDay{NodeID: node, Window: window, Day: d, Grade: grade, OnTimeHandoverRate: 0.9, LateAckRate: 0.02, RejectRate: reject,
		ExpiryRate: 0.01, PromiseKeptRate: 0.95, FeedFreshnessP95Minutes: 38, Observations: 1874, Updates: updates, ComputedAt: d.Add(10 * time.Hour)}
}

func TestScorecardHistoryReport(t *testing.T) {
	asOf := now.Add(-90 * time.Second)
	r := &fakeReader{last: &asOf, days: []report.ScorecardDay{day(nov2, "node-1", "30d", "A", 0.01, 0), day(nov3, "node-1", "30d", "B", 0.05, 3)}}
	code, ct, body := serve(t, &reportshttp.Server{Reader: r}, http.MethodGet, "/reports/scorecard-history?from=2026-11-03&to=2026-11-03&nodeId=node-1&window=30d")
	if code != http.StatusOK || ct != "application/json" {
		t.Fatalf("status %d content-type %s", code, ct)
	}
	want := map[string]any{
		"from": "2026-11-03", "to": "2026-11-03", "nodeId": "node-1", "window": "30d",
		"rows": []any{map[string]any{
			"nodeId": "node-1", "window": "30d", "day": "2026-11-03", "grade": "B", "provisional": false,
			"previousGrade": "A", "gradeChanged": true,
			"onTimeHandoverRate": 0.9, "lateAckRate": 0.02, "rejectRate": 0.05, "expiryRate": 0.01, "promiseKeptRate": 0.95,
			"feedFreshnessP95Minutes": 38.0, "observations": 1874.0, "updates": 3.0, "computedAt": "2026-11-03T10:00:00Z",
		}},
		"freshness": map[string]any{"asOf": "2026-11-08T18:28:30Z", "lagSeconds": 90.0},
	}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body = %v\nwant %v", body, want)
	}
	q := r.askedScorecard
	if q.NodeID != "node-1" || q.Window != "30d" || !q.CarryIn || !q.From.Equal(nov3) || !q.To.Equal(nov3.Add(24*time.Hour)) {
		t.Fatalf("asked = %+v", q)
	}
}

func TestScorecardHistoryDefaultsToThirtyDaysAndBothWindows(t *testing.T) {
	r := &fakeReader{}
	_, _, body := serve(t, &reportshttp.Server{Reader: r}, http.MethodGet, "/reports/scorecard-history")
	if body["from"] != "2026-10-10" || body["to"] != "2026-11-08" || body["nodeId"] != nil || body["window"] != nil {
		t.Fatalf("range = %v..%v node %v window %v", body["from"], body["to"], body["nodeId"], body["window"])
	}
	if rows, ok := body["rows"].([]any); !ok || len(rows) != 0 {
		t.Fatalf("rows = %#v, want []", body["rows"])
	}
	if r.askedScorecard.Window != "" || r.askedScorecard.NodeID != "" {
		t.Fatalf("asked = %+v", r.askedScorecard)
	}
	if !reflect.DeepEqual(body["freshness"], map[string]any{"asOf": nil, "lagSeconds": nil}) {
		t.Fatalf("freshness = %v, want explicit nulls", body["freshness"])
	}
}

func TestProvisionalRowKeepsItsRatesAndNullStaysNull(t *testing.T) {
	d := day(nov3, "node-1", "7d", "PROVISIONAL", 0.5, 1)
	d.RejectRate = nan()
	_, _, body := serve(t, &reportshttp.Server{Reader: &fakeReader{days: []report.ScorecardDay{d}}}, http.MethodGet, "/reports/scorecard-history?from=2026-11-03&to=2026-11-03")
	row := body["rows"].([]any)[0].(map[string]any)
	if row["provisional"] != true || row["previousGrade"] != nil || row["gradeChanged"] != false {
		t.Fatalf("row = %v", row)
	}
	if v, ok := row["rejectRate"]; !ok || v != nil {
		t.Fatalf("a NaN rate must be an explicit null, got %v (present %v)", v, ok)
	}
}

func TestGradeMixReport(t *testing.T) {
	r := &fakeReader{days: []report.ScorecardDay{day(nov3, "node-1", "30d", "A", 0, 1), day(nov3, "node-2", "30d", "PROVISIONAL", 0, 1)}}
	code, _, body := serve(t, &reportshttp.Server{Reader: r}, http.MethodGet, "/reports/grade-mix?from=2026-11-03&to=2026-11-03")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	row := body["rows"].([]any)[0].(map[string]any)
	if row["day"] != "2026-11-03" || row["nodes"] != 2.0 || row["provisionalShare"] != 0.5 {
		t.Fatalf("row = %v", row)
	}
	mix := row["byGrade"].([]any)
	if len(mix) != 6 || mix[0].(map[string]any)["grade"] != "A" || mix[0].(map[string]any)["nodes"] != 1.0 || mix[5].(map[string]any)["grade"] != "UNRECOGNISED" {
		t.Fatalf("byGrade = %v", mix)
	}
	if r.askedScorecard.Window != "30d" || !r.askedScorecard.CarryIn {
		t.Fatalf("the mix reads the 30d window with carry-in, asked %+v", r.askedScorecard)
	}
}

func TestTierEligibilityReport(t *testing.T) {
	r := &fakeReader{
		flips:   []report.TierDay{{Day: nov3, Tier: "SAME_DAY", Eligible: false, Flips: 2}, {Day: nov3, Tier: "SAME_DAY", Eligible: true, Flips: 1}},
		tierNow: []report.TierNow{{Tier: "SAME_DAY", Ineligible: 1}},
		known:   4,
	}
	code, _, body := serve(t, &reportshttp.Server{Reader: r}, http.MethodGet, "/reports/tier-eligibility?from=2026-11-03&to=2026-11-03&nodeId=node-1&tier=SAME_DAY")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	want := map[string]any{
		"from": "2026-11-03", "to": "2026-11-03", "nodeId": "node-1", "tier": "SAME_DAY",
		"rows": []any{map[string]any{"day": "2026-11-03", "tier": "SAME_DAY", "suspended": 2.0, "reinstated": 1.0}},
		"current": map[string]any{"knownNodes": 4.0, "tiers": []any{
			map[string]any{"tier": "SAME_DAY", "eligible": 3.0, "ineligible": 1.0},
			map[string]any{"tier": "NEXT_DAY", "eligible": 4.0, "ineligible": 0.0},
		}},
		"freshness": map[string]any{"asOf": nil, "lagSeconds": nil},
	}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("body = %v\nwant %v", body, want)
	}
	if r.askedTier.Tier != "SAME_DAY" || r.askedTier.NodeID != "node-1" || r.askedNode != "node-1" {
		t.Fatalf("asked = %+v node %q", r.askedTier, r.askedNode)
	}
}

func TestThresholdBreachesReport(t *testing.T) {
	r := &fakeReader{breach: []report.BreachDay{{Day: nov3, Metric: "rejectRate", NodeID: "node-1", Count: 3}, {Day: nov3, Metric: "rejectRate", NodeID: "node-2", Count: 1}}}
	code, _, body := serve(t, &reportshttp.Server{Reader: r}, http.MethodGet, "/reports/threshold-breaches?from=2026-11-03&to=2026-11-03&metric=rejectRate")
	if code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	row := body["rows"].([]any)[0].(map[string]any)
	want := map[string]any{"day": "2026-11-03", "metric": "rejectRate", "breaches": 4.0, "nodesAffected": 2.0, "breachesOther": 0.0,
		"topNodes": []any{map[string]any{"nodeId": "node-1", "breaches": 3.0}, map[string]any{"nodeId": "node-2", "breaches": 1.0}}}
	if !reflect.DeepEqual(row, want) {
		t.Fatalf("row = %v\nwant %v", row, want)
	}
	if r.askedBreach.Metric != "rejectRate" {
		t.Fatalf("asked = %+v", r.askedBreach)
	}
}

func TestFreshness(t *testing.T) {
	_, _, body := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, "/reports/freshness")
	if v, ok := body["asOf"]; !ok || v != nil || body["lagSeconds"] != nil {
		t.Fatalf("before the first event = %v, want explicit nulls", body)
	}
	asOf := now.Add(-90 * time.Second)
	_, _, body = serve(t, &reportshttp.Server{Reader: &fakeReader{last: &asOf}}, http.MethodGet, "/reports/freshness")
	if body["asOf"] != "2026-11-08T18:28:30Z" || body["lagSeconds"] != 90.0 {
		t.Fatalf("freshness = %v", body)
	}
}

func assertProblem(t *testing.T, code int, ct string, body map[string]any, wantCode int, wantSlug string) {
	t.Helper()
	if code != wantCode || ct != "application/problem+json" || body["type"] != wantSlug || body["status"] != float64(wantCode) || body["title"] == "" {
		t.Fatalf("got %d %s %v, want %d problem %s", code, ct, body, wantCode, wantSlug)
	}
}

var reportPaths = []string{"/reports/scorecard-history", "/reports/grade-mix", "/reports/tier-eligibility", "/reports/threshold-breaches"}

func TestInvalidRangeIsAProblemOnEveryReport(t *testing.T) {
	for _, p := range reportPaths {
		for _, q := range []string{"?from=2026-11-05&to=2026-11-04", "?from=nope", "?to=2026-13-01", "?from=2025-01-01&to=2026-11-01"} {
			code, ct, body := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, p+q)
			assertProblem(t, code, ct, body, http.StatusBadRequest, "invalid-report-range")
		}
	}
}

func TestInvalidFiltersAreProblems(t *testing.T) {
	bad := []string{
		"/reports/scorecard-history?window=90d", "/reports/scorecard-history?nodeId=" + strings.Repeat("a", 129), "/reports/scorecard-history?nodeId=a%0Ab",
		"/reports/tier-eligibility?tier=SAME", "/reports/tier-eligibility?nodeId=a%0Ab", "/reports/threshold-breaches?metric=a%0Ab",
		"/reports/threshold-breaches?metric=" + strings.Repeat("a", 129),
	}
	for _, target := range bad {
		code, ct, body := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, target)
		assertProblem(t, code, ct, body, http.StatusBadRequest, "invalid-parameter")
	}
	for _, ok := range []string{"/reports/scorecard-history?nodeId=" + strings.Repeat("a", 128), "/reports/scorecard-history?window=7d", "/reports/tier-eligibility?tier=NEXT_DAY"} {
		if code, _, _ := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, ok); code != http.StatusOK {
			t.Fatalf("%s = %d, want 200", ok, code)
		}
	}
}

func TestReaderFailureIsAnOpaque500(t *testing.T) {
	r := &fakeReader{err: errors.New("pq: password authentication failed for secret-role")}
	for _, path := range append([]string{"/reports/freshness"}, reportPaths...) {
		code, ct, body := serve(t, &reportshttp.Server{Reader: r}, http.MethodGet, path)
		assertProblem(t, code, ct, body, http.StatusInternalServerError, "internal-error")
		if strings.Contains(body["detail"].(string), "secret") {
			t.Fatalf("%s leaked the cause: %v", path, body)
		}
	}
}

// Each read of a report can fail on its own; none may produce a partial 200.
func TestEveryReadFailureFailsTheWholeReport(t *testing.T) {
	boom := errors.New("down")
	for path, reads := range map[string][]string{
		"/reports/scorecard-history":  {"scorecards", "last"},
		"/reports/grade-mix":          {"scorecards", "last"},
		"/reports/tier-eligibility":   {"flips", "tiernow", "known", "last"},
		"/reports/threshold-breaches": {"breaches", "last"},
	} {
		for _, read := range reads {
			code, ct, body := serve(t, &reportshttp.Server{Reader: &fakeReader{err: boom, failOn: read}}, http.MethodGet, path)
			if code != http.StatusInternalServerError {
				t.Errorf("%s fails on %s: status %d, want 500", path, read, code)
				continue
			}
			assertProblem(t, code, ct, body, http.StatusInternalServerError, "internal-error")
		}
	}
}

func TestUnknownPathAndWriteMethodsAreProblems(t *testing.T) {
	code, ct, body := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, "/reports/nope")
	assertProblem(t, code, ct, body, http.StatusNotFound, "not-found")
	code, ct, body = serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodPost, "/reports/grade-mix")
	assertProblem(t, code, ct, body, http.StatusMethodNotAllowed, "method-not-allowed")
}

func TestUnknownQueryParameterIsAProblem(t *testing.T) {
	for _, target := range []string{"/reports/grade-mix?colour=red", "/reports/grade-mix?window=7d", "/reports/grade-mix?nodeId=node-1", "/reports/threshold-breaches?tier=SAME_DAY"} {
		code, ct, body := serve(t, &reportshttp.Server{Reader: &fakeReader{}}, http.MethodGet, target)
		assertProblem(t, code, ct, body, http.StatusBadRequest, "unknown-query-parameter")
	}
}

func TestHealthAndReadiness(t *testing.T) {
	if code, _, body := serve(t, &reportshttp.Server{}, http.MethodGet, "/healthz"); code != http.StatusOK || body["status"] != "ok" {
		t.Fatalf("healthz = %d %v", code, body)
	}
	if code, _, body := serve(t, &reportshttp.Server{Ping: fakePing{}}, http.MethodGet, "/readyz"); code != http.StatusOK || body["status"] != "ready" {
		t.Fatalf("readyz = %d %v", code, body)
	}
	code, ct, body := serve(t, &reportshttp.Server{Ping: fakePing{err: errors.New("down")}}, http.MethodGet, "/readyz")
	assertProblem(t, code, ct, body, http.StatusServiceUnavailable, "dependency-unavailable")
	draining := &reportshttp.Server{}
	draining.SetNotReady()
	if code, _, body := serve(t, draining, http.MethodGet, "/readyz"); code != http.StatusServiceUnavailable || body["status"] != "not_ready" {
		t.Fatalf("draining readyz = %d %v", code, body)
	}
}
