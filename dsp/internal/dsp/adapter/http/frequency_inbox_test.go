//go:build consentlive && frequencylive

package http

import (
	"github.com/songfei1983/open-ads/identity/consenttest"
	"net/http/httptest"
	"os"
	"testing"
)

func TestDSPFrequencyInbox(t *testing.T) {
	if os.Getenv("INBOX_SQL") != "" {
		consenttest.Serve(t, frequencyInbox)
		return
	}
	w := httptest.NewRecorder()
	frequencyInbox(nil, consenttest.Setup{}).ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "POST", "/", nil))
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
}
