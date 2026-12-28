package rbac

import (
	"encoding/json"
	"github.com/google/uuid"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Unauthenticated calls exercise the real mux without granting any permission.
func TestOpenAPIRoutes(t *testing.T) {
	raw, err := os.ReadFile("../docs/admin-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct{ Responses map[string]json.RawMessage }
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	h, err := NewSyntheticHandler(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for path, methods := range doc.Paths {
		for method, op := range methods {
			req := httptest.NewRequestWithContext(t.Context(), strings.ToUpper(method), strings.ReplaceAll(path, "{id}", uuid.NewString()), nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if w.Code != 401 || op.Responses["401"] == nil || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(method, path, w.Code)
			}
			count++
		}
	}
	if count != 12 {
		t.Fatal("operation count", count)
	}
}
