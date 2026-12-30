//go:build consentlive

package dmp

import (
	"bytes"
	"crypto/tls"
	"database/sql"
	"io"
	"net/http"
)

// SyntheticInbox is mounted only on a dedicated, client-authenticated listener.
// A prebound ticket selects one request. No labels may be read back or reused.
func SyntheticInbox(db *sql.DB, ticket string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.TLS.Version != tls.VersionTLS13 || len(r.TLS.VerifiedChains) == 0 || len(ticket) != 64 || r.RequestURI != "/internal/v1/synthetic-lookup/"+ticket {
			w.WriteHeader(403)
			return
		}
		switch r.Method {
		case http.MethodPost:
			if !matchLookup(r) {
				w.WriteHeader(400)
				return
			}
			_, err := db.ExecContext(r.Context(), "INSERT INTO lookup_receipt(ticket,matched) VALUES(?,1) ON DUPLICATE KEY UPDATE ticket=ticket", ticket)
			if err != nil {
				w.WriteHeader(503)
				return
			}
		case http.MethodGet:
			var matched bool
			if db.QueryRowContext(r.Context(), "SELECT matched FROM lookup_receipt WHERE ticket=?", ticket).Scan(&matched) != nil || !matched {
				w.WriteHeader(404)
				return
			}
		default:
			w.WriteHeader(405)
			return
		}
		w.Header().Set("X-Receipt-ID", ticket)
		w.WriteHeader(204)
	})
}

// Only a canonical, synthetic, single-label result can enter the SSP decoder.
func matchLookup(r *http.Request) bool {
	const allowed = `{"segments":[{"id":"synthetic-sports"}]}`
	b, err := io.ReadAll(io.LimitReader(r.Body, int64(len(allowed)+1)))
	if err != nil || string(b) != allowed || r.Header.Get("Content-Type") != "application/json" {
		return false
	}
	resp := &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(b))}
	segments, err := decodeSegments(r.Context(), resp, 1)
	return err == nil && len(segments) == 1 && segments[0].ID == "synthetic-sports" && segments[0].Name == ""
}
