//go:build consentlive && reportlive && projectionlive && financeprojection

package synthetic

import (
	"net/http"

	"github.com/songfei1983/open-ads/identity/watermark"
)

// ReportAdmission serves one configured synthetic measurement scope behind
// its dedicated mTLS listener. No caller-selected tenant, cut or time proof.
func (g *Attribution) ReportAdmission(supply, demand watermark.Reader) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("Report-State", string(watermark.Unknown))
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || r.Method != "GET" || r.RequestURI != "/report" || g.scope.Purpose != "measurement" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		ctx := r.Context()
		if _, err := g.Prepare(ctx, []byte("report/v1/USD/7d")); err != nil {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		_, state := watermark.Read(ctx, supply, demand, g.scope.Tenant)
		if state == watermark.Unknown {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		reason := "sequence"
		if state == watermark.Confirmed {
			// Neither primary certifies event-time completeness yet. No finalize.
			reason = "event-time"
		}
		h.Set("Report-State", string(watermark.Pending))
		h.Set("Report-Reason", reason)
		w.WriteHeader(http.StatusAccepted)
	})
}
