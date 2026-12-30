//go:build consentlive

package dmp

import (
	"database/sql"
	"github.com/songfei1983/open-ads/identity/consenttest"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSSPInbox(t *testing.T) {
	if os.Getenv("INBOX_SQL") == "" {
		// A standalone package run has no trusted channel. Even the expected
		// path cannot reach storage without an authenticated transport.
		id := strings.Repeat("a", 64)
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/internal/v1/synthetic-lookup/"+id, nil)
		w := httptest.NewRecorder()
		SyntheticInbox(nil, id).ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal("plaintext accepted")
		}
		return
	}
	consenttest.Serve(t, func(db *sql.DB, c consenttest.Setup) http.Handler { return SyntheticInbox(db, c.Ticket) })
}

func TestLookupLabels(t *testing.T) {
	const good = `{"segments":[{"id":"synthetic-sports"}]}`
	for _, body := range []string{good, good + " ", `{"segments":[{"id":"other"}]}`, `{"user":{}}`} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if matchLookup(r) != (body == good) {
			t.Fatal("label validation")
		}
	}
}
