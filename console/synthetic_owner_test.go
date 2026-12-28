package main

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/identity/rbac"
)

func TestOwnerConsole(t *testing.T) {
	f, err := rbac.NewFence(&sql.DB{}, &sql.DB{}, &sql.DB{})
	if err != nil {
		t.Fatal(err)
	}
	s := browserPerson(1)
	if _, _, err := newOwnerConsole("localhost", f, []rbac.Session{s}); err == nil {
		t.Fatal("readonly")
	}
	if _, _, err := newOwnerConsole("localhost", nil, nil); err == nil {
		t.Fatal("fence")
	}
	s.Grants = []rbac.Binding{{Role: "tenant_admin", Scope: "tenant", Target: s.Subject.Tenant}}
	h, keys, err := newOwnerConsole("localhost", f, []rbac.Session{s})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "POST", "https://localhost/session", nil)
	req.Header.Set("Origin", "https://localhost")
	req.Header.Set("X-Login-Ticket", keys[0])
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 204 || w.Header().Get("X-Workspace") != "tenant_admin" || w.Header().Get("X-Advertiser-ID") != "" {
		t.Fatal("owner login")
	}
	for _, path := range []string{"/", "/owner.js"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", "https://localhost"+path, nil))
		if w.Code != 200 {
			t.Fatal(path)
		}
	}
}

func TestOwnerTargets(t *testing.T) {
	const id = "05000000-0000-0000-0000-000000000000"
	for _, tc := range []struct {
		path, method, target string
		code                 int
	}{
		{"/owner/organizations/list", "GET", "organizations?cursor=a%26b&limit=1", 200},
		{"/owner/memberships/detail", "GET", "memberships/" + id, 200},
		{"/owner/organizations/create", "POST", "organizations", 200},
		{"/owner/role-bindings/revoke", "DELETE", "role-bindings/" + id, 200},
		{"/owner/role-bindings/create", "", "", 404},
		{"/owner/memberships/revoke", "", "", 404},
		{"/owner/organizations", "", "", 404},
		{"/owner/organizations/create", "forged", "", 403},
		{"/owner/memberships/create", "duplicate", "", 400},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "https://localhost"+tc.path, strings.NewReader("{}"))
		r.Header.Set("X-Limit", "1")
		r.Header.Set("X-Cursor", "a&b")
		r.Header.Set("X-Object-ID", id)
		r.Header.Set("If-Match", `"1"`)
		r.Header.Set("Idempotency-Key", id)
		if tc.method == "forged" {
			r.Header.Set("X-Actor", "bad")
		}
		if tc.method == "duplicate" {
			r.Header.Add("X-Object-ID", id)
		}
		c := syntheticConsole{iam: http.HandlerFunc(func(w http.ResponseWriter, got *http.Request) {
			if got.Method != tc.method || got.URL.String() != "/admin/v2/"+tc.target || got.Header.Get("Authorization") != "Bearer server" {
				t.Error(tc.path)
			}
			w.WriteHeader(200)
		})}
		w := httptest.NewRecorder()
		c.owner(w, r, browserGrant{bearer: "server"})
		if w.Code != tc.code {
			t.Fatal(tc.path, w.Code)
		}
	}
}
