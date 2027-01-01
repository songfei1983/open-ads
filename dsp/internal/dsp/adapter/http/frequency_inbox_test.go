//go:build consentlive && frequencylive

package http

import (
	"database/sql"
	"github.com/songfei1983/open-ads/identity/consenttest"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestDSPFrequencyInbox(t *testing.T) {
	if os.Getenv("INBOX_SQL") != "" {
		consenttest.Serve(t, func(db *sql.DB, c consenttest.Setup) http.Handler {
			if c.FrequencyPins == nil {
				return frequencyInbox(db, c)
			}
			return twentyInbox(t, db, c)
		})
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

// One private listener, one tenant. Only the parent process registers pins.
func twentyInbox(t *testing.T, db *sql.DB, c consenttest.Setup) http.Handler {
	if len(c.FrequencyPins) != 20 {
		t.Fatal("pin count")
	}
	routes := make(map[string]http.Handler, 20)
	for _, pin := range c.FrequencyPins {
		path := "/internal/v1/synthetic-frequency/" + pin.Ticket
		if routes[path] != nil {
			t.Fatal("duplicate ticket")
		}
		c.Ticket, c.FrequencyHold, c.FrequencyDigest = pin.Ticket, pin.Hold, pin.Digest
		routes[path] = frequencyInbox(db, c)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := routes[r.RequestURI]
		if h == nil {
			w.WriteHeader(403)
			return
		}
		if r.Method == http.MethodPost && r.RequestURI == "/internal/v1/synthetic-frequency/"+c.FrequencyPins[0].Ticket {
			h.ServeHTTP(httptest.NewRecorder(), r)
			panic(http.ErrAbortHandler)
		}
		h.ServeHTTP(w, r)
	})
}
