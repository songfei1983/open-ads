//go:build qualitylive

package quality

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Malformed commands must stop before any IAM or database access.
func TestTicketRejectsAmbiguousEnvelope(t *testing.T) {
	handler := TicketHandler(nil)
	id := strings.Repeat("a", 32)
	for _, path := range []string{"actions", "receipt"} {
		for _, tc := range []struct {
			name, body         string
			auth, keys, status int
		}{
			{"missing credential", "{}", 0, 1, 401},
			{"duplicate credential", "{}", 2, 1, 401},
			{"duplicate key", "{}", 1, 2, 400},
			{"duplicate action", `{"action":"decide","action":"close"}`, 1, 1, 400},
			{"forged actor", `{"actor":"owner"}`, 1, 1, 400},
			{"trailing object", `{}{}`, 1, 1, 400},
			{"oversize", `{"evidence":"` + strings.Repeat("b", 1024) + `"}`, 1, 1, 400},
		} {
			t.Run(path+"/"+tc.name, func(t *testing.T) {
				req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/admin/v2/quality/tickets/"+id+"/"+path, strings.NewReader(tc.body))
				req.Header.Set("Content-Type", "application/json")
				for range tc.auth {
					req.Header.Add("Authorization", "Bearer synthetic")
				}
				for range tc.keys {
					req.Header.Add("Idempotency-Key", id)
				}
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				if w.Code != tc.status || w.Body.Len() != 0 || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Ticket-Recovery") != "" {
					t.Fatalf("status=%d body=%d headers=%v", w.Code, w.Body.Len(), w.Header())
				}
			})
		}
	}
}
