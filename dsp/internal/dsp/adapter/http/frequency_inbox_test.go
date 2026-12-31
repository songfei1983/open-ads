//go:build consentlive && frequencylive

package http

import (
	"github.com/songfei1983/open-ads/identity/consenttest"
	"net/http/httptest"
	"os"
	"strings"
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

func TestInvalidFrequencyBinding(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "POST", "/", nil)
	for _, body := range []string{"{", "{}", `{"binding":"` + strings.Repeat("z", 64) + `"}`} {
		if recordFrequency(nil, consenttest.Setup{}, r, []byte(body)) == nil {
			t.Fatal("invalid binding")
		}
	}
}
