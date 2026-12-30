//go:build consentlive && qualitylive

package http

import (
	"crypto/tls"
	"crypto/x509"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/identity/consenttest"
)

func TestDSPBrandInbox(t *testing.T) {
	if os.Getenv("INBOX_SQL") != "" {
		consenttest.Serve(t, brandInbox)
		return
	}
	ticket := strings.Repeat("a", 64)
	handler := brandInbox(nil, consenttest.Setup{Ticket: ticket})
	for _, tc := range []struct {
		method, body string
		tls          bool
		want         int
	}{
		{"POST", "", false, 403}, {"POST", `{"v":1,"outcome":"unknown"}`, true, 403},
		{"POST", `{"v":1,"outcome":"allow","actor":"fake"}`, true, 403},
		{"POST", strings.Repeat("a", 256), true, 403}, {"PUT", "", true, 405},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.method, "/internal/v1/synthetic-brand/"+ticket, strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		if tc.tls {
			r.TLS = &tls.ConnectionState{Version: tls.VersionTLS13, VerifiedChains: [][]*x509.Certificate{{}}}
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatal(w.Code)
		}
	}
}
