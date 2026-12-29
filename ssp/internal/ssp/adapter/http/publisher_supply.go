//go:build inventorylive

package http

import (
	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"net/http"
)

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
		s.servePublishedSupply(w, r, m, observability.RequestIDFromContext(r.Context()))
	})).ServeHTTP(w, r)
}
