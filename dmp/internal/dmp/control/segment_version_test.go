package control

import (
	"context"
	"github.com/songfei1983/open-ads/identity/rbac"
	"net/http/httptest"
	"testing"
)

func TestSegmentHTTPBoundary(t *testing.T) {
	h := segmentHandler(func(ctx context.Context, token string, f func(context.Context, rbac.ID) (uint64, error)) (uint64, error) {
		if token == "missing" {
			return f(ctx, rbac.ID{1})
		}
		return 0, rbac.ErrUnauthenticated
	}, nil)
	const path = "/admin/v2/segments/same/version"
	for _, tc := range []struct {
		verb, path, token string
		status            int
	}{
		{"POST", path, "", 404}, {"GET", path + "?tenant=b", "", 404}, {"GET", "/admin/v1/segments", "", 404},
		{"GET", path, "", 401}, {"GET", path, "bad", 401}, {"GET", path, "missing", 404},
	} {
		r := httptest.NewRequestWithContext(t.Context(), tc.verb, tc.path, nil)
		if tc.token != "" {
			r.Header.Set("Authorization", "Bearer "+tc.token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.status || w.Body.Len() != 0 {
			t.Fatal(tc, w.Code)
		}
	}
}
