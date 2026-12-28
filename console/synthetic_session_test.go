package main

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
)

func browserPerson(id byte) rbac.Session {
	p := rbac.Principal{Tenant: rbac.ID{id}, Actor: rbac.ID{2}, Membership: rbac.ID{3}, Organization: rbac.ID{4}, Kind: "publisher", Epoch: 2}
	return rbac.Session{Subject: p, Grants: []rbac.Binding{{Role: "readonly", Scope: "organization", Target: p.Organization}}, Expires: time.Now().Add(time.Hour)}
}

type browserClient struct {
	srv    *httptest.Server
	cookie *http.Cookie
	csrf   string
}

func (b *browserClient) post(t *testing.T, path, ticket string, status int) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", b.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", b.srv.URL)
	if ticket == "cross" {
		req.Header.Set("Origin", "https://example.invalid")
	}
	req.Header.Set("X-Login-Ticket", ticket)
	req.Header.Set("X-CSRF-Token", b.csrf)
	req.Header.Set("Authorization", "Bearer forged")
	req.Header.Set("X-Tenant-ID", "forged")
	if b.cookie != nil {
		req.AddCookie(b.cookie)
	}
	res, err := b.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := res.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != status || res.Header.Get("Authorization") != "" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d want %d", res.StatusCode, status)
	}
	if path == "/session" && status == 204 {
		b.cookie = res.Cookies()[0]
		b.csrf = res.Header.Get("X-CSRF-Token")
		b.checkCookie(t)
	}
	return string(body)
}

func TestSyntheticConsoleSession(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	defer srv.Close()
	p := browserPerson(1)
	c, keys, err := newSyntheticConsole(srv.Listener.Addr().String(), &sql.DB{}, []rbac.Session{p, p})
	if err != nil {
		t.Fatal(err)
	}
	c.iam = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/admin/v2/organizations/04000000-0000-0000-0000-000000000000" || len(r.Header) != 1 || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") || r.Header.Get("Authorization") == "Bearer forged" {
			t.Error("unsafe proxy")
		}
		w.WriteHeader(200)
	})
	srv.Config.Handler = c
	srv.StartTLS()
	b := browserClient{srv: srv}
	b.post(t, "/session", "cross", 403)
	b.post(t, "/organization", "", 401)
	b.post(t, "/session", keys[0], 204)
	b.post(t, "/session", keys[0], 401)
	b.post(t, "/organization", "", 200)
	b.post(t, "/organization?tenant=b", "", 404)
	b.post(t, "/admin/v1", "", 404)
	csrf := b.csrf
	b.csrf = ""
	b.post(t, "/logout", "", 403)
	b.csrf = csrf
	b.post(t, "/logout", "", 204)
	b.post(t, "/organization", "", 401)
	b.post(t, "/session", keys[1], 204)
	c.mu.Lock()
	g := c.sessions[b.cookie.Value]
	g.until = time.Now().Add(-time.Second)
	c.sessions[b.cookie.Value] = g
	c.mu.Unlock()
	b.post(t, "/organization", "", 401)
	for i := range 3 {
		bad := browserPerson(1)
		switch i {
		case 0:
			bad.Subject.Service = true
		case 1:
			bad.Grants = nil
		case 2:
			bad.Subject.Actor = rbac.ID{}
		}
		if _, _, err := newSyntheticConsole("localhost", &sql.DB{}, []rbac.Session{bad}); err == nil {
			t.Fatal(i)
		}
	}
	if _, _, err := newSyntheticConsole("", nil, nil); err == nil {
		t.Fatal("invalid config")
	}
}

func (b *browserClient) checkCookie(t *testing.T) {
	t.Helper()
	if !b.cookie.HttpOnly || !b.cookie.Secure || b.cookie.SameSite != http.SameSiteStrictMode || b.cookie.MaxAge < 1 || b.cookie.MaxAge > 120 || b.csrf == "" {
		t.Fatal("cookie/CSRF")
	}
}
