package httpobs

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/riandyrn/otelchi"
	otelchimetric "github.com/riandyrn/otelchi/metric"
)

// UseObservability installs the fleet's standard HTTP chain on r, outermost
// first: RequestID, the otelchi server span, the request-duration and
// active-request metrics, the request log and panic recovery (recoverer;
// nil means chi's middleware.Recoverer). The probe paths are kept out of spans,
// metrics and request logs. Call it before registering routes, and after
// telemetry.Setup (the metrics bind the global MeterProvider here).
func UseObservability(r chi.Router, serviceName string, logger *slog.Logger, recoverer func(http.Handler) http.Handler) {
	if recoverer == nil {
		recoverer = middleware.Recoverer
	}
	cfg := otelchimetric.NewBaseConfig(serviceName)
	r.Use(
		middleware.RequestID,
		otelchi.Middleware(serviceName, otelchi.WithChiRoutes(r),
			otelchi.WithFilter(func(r *http.Request) bool { return !quietPaths[r.URL.Path] })),
		skipProbes(otelchimetric.NewServerRequestDuration(cfg)),
		skipProbes(otelchimetric.NewServerActiveRequests(cfg)),
		RequestLogger(logger),
		recoverer,
	)
}

// skipProbes applies mw to every request except the probe paths.
func skipProbes(mw func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		wrapped := mw(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if quietPaths[r.URL.Path] {
				next.ServeHTTP(w, r)
				return
			}
			wrapped.ServeHTTP(w, r)
		})
	}
}
