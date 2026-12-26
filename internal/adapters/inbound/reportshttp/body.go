package reportshttp

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/claudioed/node-performance/internal/errdesc"

	"github.com/claudioed/node-performance/internal/analytics/report"
)

// Wire bodies (camelCase, apis/openapi.yaml tag `reports`). A figure with no
// defined value is an explicit null, never a zero and never omitted.

type freshnessBody struct {
	AsOf       *time.Time `json:"asOf"`
	LagSeconds *float64   `json:"lagSeconds"`
}

func freshnessOf(f report.Freshness) freshnessBody {
	return freshnessBody{AsOf: f.AsOf, LagSeconds: f.LagSeconds}
}

type historyRowBody struct {
	NodeID                  string    `json:"nodeId"`
	Window                  string    `json:"window"`
	Day                     string    `json:"day"`
	Grade                   string    `json:"grade"`
	Provisional             bool      `json:"provisional"`
	PreviousGrade           *string   `json:"previousGrade"`
	GradeChanged            bool      `json:"gradeChanged"`
	OnTimeHandoverRate      *float64  `json:"onTimeHandoverRate"`
	LateAckRate             *float64  `json:"lateAckRate"`
	RejectRate              *float64  `json:"rejectRate"`
	ExpiryRate              *float64  `json:"expiryRate"`
	PromiseKeptRate         *float64  `json:"promiseKeptRate"`
	FeedFreshnessP95Minutes int       `json:"feedFreshnessP95Minutes"`
	Observations            int       `json:"observations"`
	Updates                 int       `json:"updates"`
	ComputedAt              time.Time `json:"computedAt"`
}

type historyBody struct {
	From      string           `json:"from"`
	To        string           `json:"to"`
	NodeID    *string          `json:"nodeId"`
	Window    *string          `json:"window"`
	Rows      []historyRowBody `json:"rows"`
	Freshness freshnessBody    `json:"freshness"`
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func historyOf(q report.ScorecardQuery, rows []report.HistoryRow, f report.Freshness) historyBody {
	out := historyBody{From: q.FirstDay(), To: q.LastDay(), NodeID: optional(q.NodeID), Window: optional(q.Window),
		Rows: make([]historyRowBody, 0, len(rows)), Freshness: freshnessOf(f)}
	for _, r := range rows {
		out.Rows = append(out.Rows, historyRowBody{
			NodeID: r.NodeID, Window: r.Window, Day: report.FormatDay(r.Day), Grade: r.Grade, Provisional: r.Provisional,
			PreviousGrade: r.PreviousGrade, GradeChanged: r.GradeChanged,
			OnTimeHandoverRate: r.OnTimeHandoverRate, LateAckRate: r.LateAckRate, RejectRate: r.RejectRate,
			ExpiryRate: r.ExpiryRate, PromiseKeptRate: r.PromiseKeptRate,
			FeedFreshnessP95Minutes: r.FeedFreshnessP95Minutes, Observations: r.Observations, Updates: r.Updates, ComputedAt: r.ComputedAt.UTC(),
		})
	}
	return out
}

type gradeCountBody struct {
	Grade string `json:"grade"`
	Nodes int    `json:"nodes"`
}

type mixRowBody struct {
	Day              string           `json:"day"`
	Nodes            int              `json:"nodes"`
	ByGrade          []gradeCountBody `json:"byGrade"`
	ProvisionalShare *float64         `json:"provisionalShare"`
}

type mixBody struct {
	From      string        `json:"from"`
	To        string        `json:"to"`
	Rows      []mixRowBody  `json:"rows"`
	Freshness freshnessBody `json:"freshness"`
}

func mixOf(rg report.Range, rows []report.MixRow, f report.Freshness) mixBody {
	out := mixBody{From: rg.FirstDay(), To: rg.LastDay(), Rows: make([]mixRowBody, 0, len(rows)), Freshness: freshnessOf(f)}
	for _, r := range rows {
		grades := make([]gradeCountBody, 0, len(r.ByGrade))
		for _, g := range r.ByGrade {
			grades = append(grades, gradeCountBody{Grade: g.Grade, Nodes: g.Nodes})
		}
		out.Rows = append(out.Rows, mixRowBody{Day: report.FormatDay(r.Day), Nodes: r.Nodes, ByGrade: grades, ProvisionalShare: r.ProvisionalShare})
	}
	return out
}

type tierRowBody struct {
	Day        string `json:"day"`
	Tier       string `json:"tier"`
	Suspended  int    `json:"suspended"`
	Reinstated int    `json:"reinstated"`
}

type tierStateBody struct {
	Tier       string `json:"tier"`
	Eligible   int    `json:"eligible"`
	Ineligible int    `json:"ineligible"`
}

type currentBody struct {
	KnownNodes int             `json:"knownNodes"`
	Tiers      []tierStateBody `json:"tiers"`
}

type tiersBody struct {
	From      string        `json:"from"`
	To        string        `json:"to"`
	NodeID    *string       `json:"nodeId"`
	Tier      *string       `json:"tier"`
	Rows      []tierRowBody `json:"rows"`
	Current   currentBody   `json:"current"`
	Freshness freshnessBody `json:"freshness"`
}

func tiersOf(q report.TierQuery, rows []report.TierRow, cur report.Current, f report.Freshness) tiersBody {
	out := tiersBody{From: q.FirstDay(), To: q.LastDay(), NodeID: optional(q.NodeID), Tier: optional(q.Tier),
		Rows: make([]tierRowBody, 0, len(rows)), Freshness: freshnessOf(f),
		Current: currentBody{KnownNodes: cur.KnownNodes, Tiers: make([]tierStateBody, 0, len(cur.Tiers))}}
	for _, r := range rows {
		out.Rows = append(out.Rows, tierRowBody{Day: report.FormatDay(r.Day), Tier: r.Tier, Suspended: r.Suspended, Reinstated: r.Reinstated})
	}
	for _, s := range cur.Tiers {
		out.Current.Tiers = append(out.Current.Tiers, tierStateBody{Tier: s.Tier, Eligible: s.Eligible, Ineligible: s.Ineligible})
	}
	return out
}

type topNodeBody struct {
	NodeID   string `json:"nodeId"`
	Breaches int    `json:"breaches"`
}

type breachRowBody struct {
	Day           string        `json:"day"`
	Metric        string        `json:"metric"`
	Breaches      int           `json:"breaches"`
	NodesAffected int           `json:"nodesAffected"`
	TopNodes      []topNodeBody `json:"topNodes"`
	BreachesOther int           `json:"breachesOther"`
}

type breachesBody struct {
	From      string          `json:"from"`
	To        string          `json:"to"`
	NodeID    *string         `json:"nodeId"`
	Metric    *string         `json:"metric"`
	Rows      []breachRowBody `json:"rows"`
	Freshness freshnessBody   `json:"freshness"`
}

func breachesOf(q report.BreachQuery, rows []report.BreachRow, f report.Freshness) breachesBody {
	out := breachesBody{From: q.FirstDay(), To: q.LastDay(), NodeID: optional(q.NodeID), Metric: optional(q.Metric),
		Rows: make([]breachRowBody, 0, len(rows)), Freshness: freshnessOf(f)}
	for _, r := range rows {
		top := make([]topNodeBody, 0, len(r.TopNodes))
		for _, k := range r.TopNodes {
			top = append(top, topNodeBody{NodeID: k.Kind, Breaches: k.Count})
		}
		out.Rows = append(out.Rows, breachRowBody{Day: report.FormatDay(r.Day), Metric: r.Metric, Breaches: r.Breaches,
			NodesAffected: r.NodesAffected, TopNodes: top, BreachesOther: r.BreachesOther})
	}
	return out
}

// problem is one RFC 9457 problem type: its status, slug (the `type`, as in
// the REST API of this service) and title.
type problem struct {
	status int
	slug   string
	title  string
}

var (
	invalidParameter      = problem{http.StatusBadRequest, "invalid-parameter", "Parameter is invalid"}
	invalidRange          = problem{http.StatusBadRequest, "invalid-report-range", "The report range is invalid"}
	unknownQueryParameter = problem{http.StatusBadRequest, "unknown-query-parameter", "Unknown query parameter"}
	notFound              = problem{http.StatusNotFound, "not-found", "Not found"}
	methodNotAllowed      = problem{http.StatusMethodNotAllowed, "method-not-allowed", "Method not allowed"}
	dependencyUnavailable = problem{http.StatusServiceUnavailable, "dependency-unavailable", "A runtime dependency is unavailable"}
	internalError         = problem{http.StatusInternalServerError, "internal-error", "Internal server error"}
)

type problemBody struct {
	Type     string `json:"type"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail"`
	Instance string `json:"instance"`
}

func writeProblem(w http.ResponseWriter, r *http.Request, p problem, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.status)
	_ = json.NewEncoder(w).Encode(problemBody{Type: p.slug, Title: p.title, Status: p.status, Detail: detail, Instance: r.URL.EscapedPath()})
}

// logSafe strips line breaks so a logged value cannot forge a log line.
var logSafe = strings.NewReplacer("\n", " ", "\r", " ")

// writeInternal logs err and answers a 500 whose detail never leaks it.
func writeInternal(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "report query failed", "error", logSafe.Replace(errdesc.Safe(err)), "path", logSafe.Replace(r.URL.Path))
	writeProblem(w, r, internalError, "an unexpected error occurred")
}
