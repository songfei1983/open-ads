//go:build rbaclive

package rbac

import (
	"encoding/json"
	"github.com/google/uuid"
	"net/http/httptest"
	"testing"
)

func TestLiveCatalog(t *testing.T) {
	db, run := liveDB(t)
	// Same object and actor identifiers, independent tenant grants.
	seed := func(tenant byte, name string) Session {
		s := sessionForTest()
		s.Subject.Tenant = ID{tenant}
		p := s.Subject
		s.Grants = []Binding{{"tenant_admin", "tenant", p.Tenant}}
		run("INSERT INTO tenant VALUES (?,2)", p.Tenant[:])
		for _, id := range []ID{{4}, {5}} {
			run("INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,?,'publisher')", p.Tenant[:], id[:], name)
		}
		run("INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", p.Tenant[:], p.Actor[:])
		run("INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", p.Tenant[:], p.Membership[:], p.Actor[:], p.Organization[:])
		run("INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'tenant_admin','tenant',?)", p.Tenant[:], p.Membership[:], p.Membership[:], p.Tenant[:])
		return s
	}
	a, b := seed(60, "A"), seed(61, "B")
	ka, kb := uuid.NewString(), uuid.NewString()
	h, err := NewSyntheticHandler(db, map[string]Session{ka: a, kb: b})
	if err != nil {
		t.Fatal(err)
	}
	get := func(key, path string, status int) []byte {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "GET", "/admin/v2/"+path, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("wanted %d got %d", status, w.Code)
		}
		return w.Body.Bytes()
	}
	checkCatalog(t, get, ka, kb)
	run("UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id=?", a.Subject.Tenant[:])
	get(ka, "memberships", 403)
	get(ka, "role-bindings/"+uuid.UUID(a.Subject.Membership).String(), 404)
	get(kb, "memberships", 200)
}

func checkCatalog(t *testing.T, get func(string, string, int) []byte, ka, kb string) {
	var first, second struct {
		Items  []record `json:"items"`
		Cursor string   `json:"next_cursor"`
	}
	if err := json.Unmarshal(get(ka, "organizations?limit=1", 200), &first); err != nil || len(first.Items) != 1 || first.Items[0].Name != "A" || first.Cursor == "" {
		t.Fatal("first page", err)
	}
	next := "organizations?cursor=" + first.Cursor
	if err := json.Unmarshal(get(ka, next, 200), &second); err != nil || len(second.Items) != 1 || second.Items[0].Name != "A" || second.Items[0].ID == first.Items[0].ID {
		t.Fatal("second page", err)
	}
	get(kb, next, 400)
	get(ka, "memberships?cursor="+first.Cursor, 400)
	for _, resource := range []string{"memberships", "role-bindings"} {
		get(ka, resource, 200)
		get(ka, resource+"/"+uuid.UUID(ID{3}).String(), 200)
		get(ka, resource+"/"+uuid.UUID(ID{7}).String(), 404)
	}
}
