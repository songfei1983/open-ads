//go:build consentlive

package http

import (
	"crypto/tls"
	"database/sql"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/identity/audience"
	"github.com/songfei1983/open-ads/identity/consenttest"
	"io"
	"net/http"
)

func disclosureInbox(db *sql.DB, c consenttest.Setup) http.Handler {
	cfg := &config.Config{AudienceKey: c.AudienceKey, AdminTenantID: c.Tenant}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.TLS.Version != tls.VersionTLS13 || len(r.TLS.VerifiedChains) == 0 || len(c.Ticket) != 64 || r.RequestURI != "/internal/v1/synthetic-disclosure/"+c.Ticket {
			w.WriteHeader(403)
			return
		}
		switch r.Method {
		case http.MethodPost:
			const permitted = `{"data":[{"id":"openads-dmp","segment":[{"id":"synthetic-sports"}]}]}`
			b, err := io.ReadAll(io.LimitReader(r.Body, int64(len(permitted)+1)))
			if err != nil || string(b) != permitted || !trustedSegments(cfg, b, b, r.Header.Get(audience.Header))["synthetic-sports"] {
				w.WriteHeader(403)
				return
			}
			if _, err = db.ExecContext(r.Context(), "INSERT INTO disclosure_receipt(ticket) VALUES(?)", c.Ticket); err != nil {
				w.WriteHeader(409)
				return
			}
		case http.MethodGet:
			var n int
			if db.QueryRowContext(r.Context(), "SELECT COUNT(*) FROM disclosure_receipt WHERE ticket=?", c.Ticket).Scan(&n) != nil || n != 1 {
				w.WriteHeader(404)
				return
			}
		default:
			w.WriteHeader(405)
			return
		}
		w.Header().Set("X-Receipt-ID", c.Ticket)
		w.WriteHeader(204)
	})
}
