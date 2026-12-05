// Package reportshttp is the read-only REST inbound adapter of the analytics
// read side (ADR 0014): GET /reports/scorecard-history, /grade-mix,
// /tier-eligibility, /threshold-breaches and /freshness over a report.Reader,
// plus /healthz and /readyz. It is served by cmd/np-reports, never by cmd/api.
// Every error is an RFC 9457 problem; there is no auth (as the rest of this
// service) and no write route.
package reportshttp

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"

	"github.com/claudioed/node-performance/internal/adapters/inbound/requestlog"
	"github.com/claudioed/node-performance/internal/analytics/report"
)

// DefaultServiceName names the server spans and the HTTP metrics when the
// composition root passes no service name.
const DefaultServiceName = "node-performance-reports"

// readyTimeout bounds the /readyz database ping.
const readyTimeout = 2 * time.Second

// maxIDLength is the bound of an id or code filter (apis/openapi.yaml).
const maxIDLength = 128

// Pinger is the readiness check of the analytical database.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Server holds the reader the report handlers call.
type Server struct {
	Reader report.Reader
	// Ping checks the analytical database for /readyz; nil means always ready.
	Ping Pinger
	// Now is the clock of the default range and the freshness lag
	// (time.Now when nil).
	Now func() time.Time

	draining atomic.Bool
}

// SetNotReady flips /readyz to 503 for good: the first step of the shutdown.
func (s *Server) SetNotReady() { s.draining.Store(true) }

func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// NewRouter builds the router. Middleware order is the fleet observability
// standard (RequestID, otelchi, the request-duration histogram, the request
// logger, Recoverer); telemetry.Setup must have run first, because
// otelchimetric binds the global MeterProvider at construction.
func NewRouter(s *Server, logger *slog.Logger, serviceName string) http.Handler {
	if serviceName == "" {
		serviceName = DefaultServiceName
	}
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// Probe endpoints (/healthz) fire every few seconds per pod; excluding them
	// from otelchi spans and the otelchimetric RED histogram keeps dashboards and
	// traces free of health-check noise.
	r.Use(otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
		otelchi.WithFilter(func(r *http.Request) bool { return r.URL.Path != "/healthz" })))
	requestDuration := otelchimetric.NewServerRequestDuration(otelchimetric.NewBaseConfig(serviceName))
	r.Use(func(next http.Handler) http.Handler {
		instrumented := requestDuration(next)
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/healthz" {
				next.ServeHTTP(w, req)
				return
			}
			instrumented.ServeHTTP(w, req)
		})
	})
	r.Use(requestlog.RequestLogger(logger))
	r.Use(middleware.Recoverer)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, r, notFound, "no resource matches the requested path")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, r, methodNotAllowed, "the reports are read-only: only GET is supported")
	})
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, statusBody{Status: "ok"}) })
	r.Get("/readyz", s.handleReadyz)
	r.Get("/reports/scorecard-history", s.handleScorecardHistory)
	r.Get("/reports/grade-mix", s.handleGradeMix)
	r.Get("/reports/tier-eligibility", s.handleTierEligibility)
	r.Get("/reports/threshold-breaches", s.handleThresholdBreaches)
	r.Get("/reports/freshness", s.handleFreshness)
	return r
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		writeJSON(w, http.StatusServiceUnavailable, statusBody{Status: "not_ready"})
		return
	}
	if s.Ping != nil {
		ctx, cancel := context.WithTimeout(r.Context(), readyTimeout)
		defer cancel()
		if err := s.Ping.Ping(ctx); err != nil {
			writeProblem(w, r, dependencyUnavailable, "not ready: analytical database")
			return
		}
	}
	writeJSON(w, http.StatusOK, statusBody{Status: "ready"})
}

// params reads the query of one report: only the named parameters are
// accepted (an unknown one is a 400), `from`/`to` always are. It returns the
// range and the raw values; a refusal has already been written.
func (s *Server) params(w http.ResponseWriter, r *http.Request, names ...string) (report.Range, map[string]string, bool) {
	q := r.URL.Query()
	for key := range q {
		if key != "from" && key != "to" && !slices.Contains(names, key) {
			writeProblem(w, r, unknownQueryParameter, "the query parameter "+strings.Map(printable, key)+" is not supported by this report")
			return report.Range{}, nil, false
		}
	}
	rg, err := report.ParseRange(q.Get("from"), q.Get("to"), s.now())
	if err != nil {
		writeProblem(w, r, invalidRange, err.Error())
		return report.Range{}, nil, false
	}
	values := map[string]string{}
	for _, n := range names {
		v := q.Get(n)
		if len(v) > maxIDLength || strings.ContainsFunc(v, unicode.IsControl) {
			writeProblem(w, r, invalidParameter, n+" must be at most 128 characters without control characters")
			return report.Range{}, nil, false
		}
		values[n] = v
	}
	return rg, values, true
}

func printable(r rune) rune {
	if unicode.IsPrint(r) {
		return r
	}
	return -1
}

func (s *Server) handleScorecardHistory(w http.ResponseWriter, r *http.Request) {
	rg, v, ok := s.params(w, r, "nodeId", "window")
	if !ok {
		return
	}
	if v["window"] != "" && !report.ValidWindow(v["window"]) {
		writeProblem(w, r, invalidParameter, "window must be one of "+strings.Join(report.Windows(), ", "))
		return
	}
	q := report.ScorecardQuery{Query: report.Query{Range: rg, NodeID: v["nodeId"]}, Window: v["window"], CarryIn: true}
	days, err := s.Reader.ScorecardDays(r.Context(), q)
	if err != nil {
		writeInternal(w, r, err)
		return
	}
	f, ok := s.freshness(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, historyOf(q, report.History(days, rg), f))
}

func (s *Server) handleGradeMix(w http.ResponseWriter, r *http.Request) {
	rg, _, ok := s.params(w, r)
	if !ok {
		return
	}
	q := report.ScorecardQuery{Query: report.Query{Range: rg}, Window: "30d", CarryIn: true}
	days, err := s.Reader.ScorecardDays(r.Context(), q)
	if err != nil {
		writeInternal(w, r, err)
		return
	}
	f, ok := s.freshness(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, mixOf(rg, report.GradeMix(days, rg, s.now()), f))
}

func (s *Server) handleTierEligibility(w http.ResponseWriter, r *http.Request) {
	rg, v, ok := s.params(w, r, "nodeId", "tier")
	if !ok {
		return
	}
	if v["tier"] != "" && !slices.Contains(report.Tiers(), v["tier"]) {
		writeProblem(w, r, invalidParameter, "tier must be one of "+strings.Join(report.Tiers(), ", "))
		return
	}
	q := report.TierQuery{Query: report.Query{Range: rg, NodeID: v["nodeId"]}, Tier: v["tier"]}
	flips, err := s.Reader.TierFlips(r.Context(), q)
	if err != nil {
		writeInternal(w, r, err)
		return
	}
	nowTiers, err := s.Reader.TierNow(r.Context(), q.NodeID)
	if err != nil {
		writeInternal(w, r, err)
		return
	}
	known, err := s.Reader.KnownNodes(r.Context(), q.NodeID)
	if err != nil {
		writeInternal(w, r, err)
		return
	}
	f, ok := s.freshness(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, tiersOf(q, report.TierRows(flips), report.TierCurrent(nowTiers, known), f))
}

func (s *Server) handleThresholdBreaches(w http.ResponseWriter, r *http.Request) {
	rg, v, ok := s.params(w, r, "nodeId", "metric")
	if !ok {
		return
	}
	q := report.BreachQuery{Query: report.Query{Range: rg, NodeID: v["nodeId"]}, Metric: v["metric"]}
	days, err := s.Reader.Breaches(r.Context(), q)
	if err != nil {
		writeInternal(w, r, err)
		return
	}
	f, ok := s.freshness(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, breachesOf(q, report.BreachRows(days), f))
}

func (s *Server) handleFreshness(w http.ResponseWriter, r *http.Request) {
	f, ok := s.freshness(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, freshnessOf(f))
}

// freshness reads the projection's freshness; a failure is already written.
func (s *Server) freshness(w http.ResponseWriter, r *http.Request) (report.Freshness, bool) {
	asOf, err := s.Reader.LastEventAt(r.Context())
	if err != nil {
		writeInternal(w, r, err)
		return report.Freshness{}, false
	}
	return report.ComputeFreshness(asOf, s.now()), true
}

type statusBody struct {
	Status string `json:"status"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
