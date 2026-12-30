//go:build inventorylive

package http

import (
	"context"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"net/http"
)

type observationKey struct{}
type supplyObservation struct{ emit func(string) }

// PublishedSupply serves a request-local projection. Inventory read access cannot
// authorize outbound bids, rendering, or notices. Reject any configured bidder.
func (s *Server) PublishedSupply(w http.ResponseWriter, r *http.Request, m *snapshot.Manifest, route *LossRoute) {
	if m == nil || len(m.DSPEndpoints) != 0 || !s.cfg.RequireSupplySignature || s.cfg.RequestSignatureTTL <= 0 {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	if route != nil && !route.bind(m) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	s.requestIDMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := observability.RequestIDFromContext(r.Context())
		if r.URL.Path == "/internal/v1/supply/impressions" {
			if route == nil || !route.Win || s.tracker == nil {
				w.WriteHeader(403)
				return
			}
			s.publishedImpression(w, r, m, id)
			return
		}
		if route != nil && route.Observe != nil {
			r = r.WithContext(context.WithValue(r.Context(), observationKey{}, &supplyObservation{}))
		}
		s.servePublishedSupply(w, r, m, id)
	})).ServeHTTP(w, r)
}
