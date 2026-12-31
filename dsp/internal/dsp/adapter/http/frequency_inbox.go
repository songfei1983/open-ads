//go:build consentlive && frequencylive

package http

import (
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"github.com/songfei1983/open-ads/identity/consenttest"
	"io"
	"net/http"
	"time"
)

// One pinned registration per private mTLS listener. POST and close serialize
// on one unique row. Nothing here is a reusable capability or a bid decision.
func frequencyInbox(db *sql.DB, c consenttest.Setup) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !frequencyPeer(c, r) {
			w.WriteHeader(403)
			return
		}
		header := "X-Receipt-ID"
		switch r.Method {
		case http.MethodPost:
			raw, err := io.ReadAll(io.LimitReader(r.Body, 513))
			if err != nil || len(raw) > 512 || r.Header.Get("Content-Type") != "application/json" || sha256.Sum256(raw) != c.FrequencyDigest || time.Now().UnixMicro() >= c.FrequencyUntil {
				w.WriteHeader(403)
				return
			}
			err = recordFrequency(db, c, r, raw)
			if err != nil {
				w.WriteHeader(409)
				return
			}
		case http.MethodPut:
			header = "X-Closed-ID"
			if !closeInbox(db, c, r) {
				w.WriteHeader(503)
				return
			}
		case http.MethodGet:
			var one int
			if db.QueryRowContext(r.Context(), "SELECT 1 FROM frequency_inbox WHERE tenant=? AND ticket=? AND digest=? AND received=1", c.Tenant, c.Ticket, c.FrequencyDigest[:]).Scan(&one) != nil {
				w.WriteHeader(404)
				return
			}
		default:
			w.WriteHeader(405)
			return
		}
		w.Header().Set(header, c.Ticket)
		w.WriteHeader(204)
	})
}
func frequencyPeer(c consenttest.Setup, r *http.Request) bool {
	return r.TLS != nil && r.TLS.Version == tls.VersionTLS13 && len(r.TLS.VerifiedChains) > 0 && len(c.Ticket) == 64 && c.Tenant != "" && c.FrequencyHold != ([32]byte{}) && c.FrequencyDigest != ([32]byte{}) && r.RequestURI == "/internal/v1/synthetic-frequency/"+c.Ticket
}
func closeInbox(db *sql.DB, c consenttest.Setup, r *http.Request) bool {
	_, err := db.ExecContext(r.Context(), "INSERT INTO frequency_inbox(tenant,ticket,digest,received,closed) VALUES(?,?,?,0,1) ON DUPLICATE KEY UPDATE closed=1", c.Tenant, c.Ticket, c.FrequencyDigest[:])
	return err == nil
}

// The exact bytes were authenticated against the locally pinned digest.
// Retain the opaque binding for digest reconstruction, never the subject.
func recordFrequency(db *sql.DB, c consenttest.Setup, r *http.Request, raw []byte) error {
	var payload struct{ Binding string }
	if err := json.Unmarshal(raw, &payload); err != nil {
		return err
	}
	var binding [32]byte
	if len(payload.Binding) != 64 {
		return hex.ErrLength
	}
	if _, err := hex.Decode(binding[:], []byte(payload.Binding)); err != nil {
		return err
	}
	_, err := db.ExecContext(r.Context(), "INSERT INTO frequency_inbox(tenant,ticket,digest,received,closed,hold_digest,until_us,request_binding) VALUES(?,?,?,1,0,?,?,?)", c.Tenant, c.Ticket, c.FrequencyDigest[:], c.FrequencyHold[:], c.FrequencyUntil, binding[:])
	return err
}
