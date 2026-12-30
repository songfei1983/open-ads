//go:build consentlive && reportlive && projectionlive && financeprojection

package synthetic

import (
	"encoding/hex"
	"net/http"

	"github.com/songfei1983/open-ads/identity/watermark"
	"github.com/songfei1983/open-ads/identity/watermark/cohort"
)

// PairedAdmission checks only a server-pinned synthetic cohort. Ready describes
// event-time coverage only. Never finalize or return a report body.
func (g *Attribution) PairedAdmission(src cohort.Sources, pin watermark.Pair) http.Handler {
	m := src.Manifest
	binding := PairedBinding(m)
	resource := "metrics/v1/USD/7d/order/" + hex.EncodeToString(m.Advertiser[:]) + "/" + hex.EncodeToString(m.Campaign[:])
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Report-State", "unknown")
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || r.Method != "GET" || r.RequestURI != "/report" || g.scope.Purpose != "measurement" || g.scope.Tenant != hex.EncodeToString(m.Tenant[:]) || g.scope.RequestBinding != resource {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		ctx := r.Context()
		if _, err := g.Prepare(ctx, binding[:]); err != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		cut, state := src.Snapshot(ctx, pin)
		if _, err := g.Prepare(ctx, binding[:]); err != nil || state == watermark.Unknown {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		reason := "seal"
		if state == watermark.Confirmed {
			window := watermark.Window{Cut: cut, Click: m.Click, AsOf: pin.Supply.End, SupplyThrough: pin.Supply.End, DemandThrough: pin.Demand.End}
			switch window.Check(cut, true) {
			case watermark.Ready:
				h.Set("Report-State", "ready")
				h.Set("Report-Reason", "delivery-disabled")
				w.WriteHeader(http.StatusNoContent)
				return
			case watermark.Pending:
				reason = "maturity"
			default:
				w.WriteHeader(http.StatusForbidden)
				return
			}
		}
		h.Set("Report-State", "pending")
		h.Set("Report-Reason", reason)
		w.WriteHeader(http.StatusAccepted)
	})
}
