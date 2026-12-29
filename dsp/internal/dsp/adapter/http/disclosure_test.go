//go:build consentlive

package http

import (
	"github.com/songfei1983/open-ads/identity/consenttest"
	"net/http/httptest"
	"os"
	"testing"
)

func TestDSPInbox(t *testing.T) {
	if os.Getenv("INBOX_SQL") == "" {
		w := httptest.NewRecorder()
		disclosureInbox(nil, consenttest.Setup{}).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "/", nil))
		if w.Code != 403 {
			t.Fatal("unauthenticated receiver")
		}
		return
	}
	consenttest.Serve(t, disclosureInbox)
}
