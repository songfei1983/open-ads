package rbac

import (
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func sessionForTest() Session {
	return Session{Subject: Principal{Tenant: ID{1}, Actor: ID{2}, Membership: ID{3}, Organization: ID{4}, Kind: "publisher", Epoch: 2},
		Grants: []Binding{{"readonly", "organization", ID{7}}, {"readonly", "organization", ID{4}}}, Expires: time.Now().Add(time.Minute)}
}

func TestSyntheticHTTP(t *testing.T) {
	db := sql.OpenDB(stubConnector{})
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s := sessionForTest()
	expired := s
	expired.Expires = time.Now().Add(-time.Second)
	live, old := uuid.NewString(), uuid.NewString()
	h, err := NewSyntheticHandler(db, map[string]Session{live: s, old: expired})
	if err != nil {
		t.Fatal(err)
	}
	s.Grants[1] = Binding{}
	path := "/admin/v2/organizations/" + uuid.UUID(ID{4}).String()
	for _, tc := range []struct {
		method, path, token string
		want                int
	}{
		{"GET", path, live, 200}, {"GET", path, old, 401}, {"GET", path, "bad", 401}, {"GET", path, "", 401},
		{"GET", path + "?tenant=other", live, 400}, {"GET", path + "x", live, 404},
		{"GET", "/admin/v2/organizations/" + uuid.UUID(ID{8}).String(), live, 404},
		{"POST", path, live, 405}, {"GET", "/admin/v1/organizations", live, 404},
	} {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("X-Actor", "forged")
		req.Header.Set("X-Tenant", "other")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want || strings.Contains(w.Body.String(), live) {
			t.Fatalf("status %d want %d", w.Code, tc.want)
		}
		if w.Code == 200 && (w.Header().Get("ETag") != "\"2\"" || !strings.Contains(w.Body.String(), "same")) {
			t.Fatal("response contract")
		}
	}
	if _, err := NewSyntheticHandler(db, map[string]Session{"weak": s}); err == nil {
		t.Fatal("weak token")
	}
}
