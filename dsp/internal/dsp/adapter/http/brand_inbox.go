//go:build consentlive && qualitylive

package http

import (
	"crypto/tls"
	"database/sql"
	"github.com/songfei1983/open-ads/identity/consenttest"
	"io"
	"net/http"
)

// One independently provisioned opaque ticket and one pinned DMP client per
// isolated inbox. No user profile, content, segmentation or bid side effects.
func brandInbox(db *sql.DB, c consenttest.Setup) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.TLS.Version != tls.VersionTLS13 || len(r.TLS.VerifiedChains) == 0 || len(c.Ticket) != 64 || r.RequestURI != "/internal/v1/synthetic-brand/"+c.Ticket {
			w.WriteHeader(403)
			return
		}
		switch r.Method {
		case http.MethodPost:
			outcome := shadowOutcome(r)
			if outcome == "" {
				w.WriteHeader(403)
				return
			}
			if _, err := db.ExecContext(r.Context(), "INSERT INTO brand_receipt(ticket,outcome) VALUES (?,?)", c.Ticket, outcome); err != nil {
				w.WriteHeader(409)
				return
			}
		case http.MethodGet:
			var one int
			if db.QueryRowContext(r.Context(), "SELECT 1 FROM brand_receipt WHERE ticket=?", c.Ticket).Scan(&one) != nil {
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

func shadowOutcome(r *http.Request) string {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 64))
	if err != nil || r.Header.Get("Content-Type") != "application/json" {
		return ""
	}
	for _, v := range []string{"allow", "review", "block"} {
		if string(raw) == `{"v":1,"outcome":"`+v+`"}` {
			return v
		}
	}
	return ""
}
