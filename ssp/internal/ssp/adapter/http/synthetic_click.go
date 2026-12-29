//go:build inventorylive

package http

import (
	"database/sql"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
	"net/http"
	"strings"
)

// PublishedLink runs under the live publisher fence. The dedicated listener
// has a private codec for exactly one approved placement.
func (s *Server) PublishedLink(w http.ResponseWriter, r *http.Request, m *snapshot.Manifest, route *LossRoute, tx *sql.Tx) {
	key := r.Header.Get("X-Supply-Key")
	ep, ok := m.SupplyByCredentialHash(snapshot.HashSHA256Hex(key))
	if !ok || route == nil || !route.Win || !route.bind(m) || r.Method != "GET" || r.ContentLength != 0 || len(r.TransferEncoding) != 0 || !s.supplyIPAllowed(r) {
		w.WriteHeader(403)
		return
	}
	if !s.verifySupplySignature(w, r, ep, key, nil, "") {
		return
	}
	renderer := render.Renderer{Clicks: s.ledger, Codec: s.codec, TenantID: route.Tenant, Metrics: s.metrics}
	raw := r.PathValue("token")
	if strings.HasPrefix(r.URL.Path, "/render/v1/") {
		renderer.Render(w, r, raw)
		return
	}
	var c token.ClickClaims
	if s.codec.Open(token.AudienceClick, raw, &c) != nil || c.TenantID != route.Tenant {
		w.WriteHeader(404)
		return
	}
	k := ledger.SourceEventKey(c.TenantID, c.AuctionID, c.BidID, c.ImpID, ledger.EventTypeImpression, 1)
	var found bool
	err := tx.QueryRowContext(r.Context(), `SELECT EXISTS(SELECT 1 FROM ssp_delivery_event WHERE tenant_id=UNHEX(?) AND publisher_id=UNHEX(?) AND placement_id=UNHEX(?) AND dsp_id=UNHEX(?) AND creative_id=UNHEX(?) AND source_event_key=?)`, route.Tenant, route.Publisher, route.Placement, route.Seat, route.Creative.ID, k[:]).Scan(&found)
	if err != nil || !found {
		w.WriteHeader(404)
		return
	}
	renderer.Click(w, r, raw)
}
