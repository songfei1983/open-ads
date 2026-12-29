package main

import (
	"github.com/songfei1983/open-ads/identity/rbac"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPublisherProxy(t *testing.T) {
	srv := httptest.NewUnstartedServer(nil)
	defer srv.Close()
	seat := publisherSeat{rbac.ID{1}, rbac.ID{2}, strings.Repeat("x", 40), time.Now().Add(time.Hour)}
	calls := 0
	ssp := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		path := "/admin/v2/publishers/01000000000000000000000000000000/placements/02000000000000000000000000000000"
		if r.Method == "POST" {
			path += "/publish"
			b, err := io.ReadAll(r.Body)
			if err != nil || string(b) != `{"version":7}` {
				t.Error("bad version")
			}
		}
		if r.URL.Path != path || r.Header.Get("Authorization") != "Bearer "+seat.Bearer || len(r.Header) != 2 {
			t.Error("proxy boundary")
		}
		w.WriteHeader(200)
	})
	host := srv.Listener.Addr().String()
	h, keys, err := newPublisherConsole(host, ssp, []publisherSeat{seat})
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = h
	srv.StartTLS()
	checkPublisherPage(t, srv, h)
	b := browserClient{srv: srv}
	b.post(t, "/session", keys[0], 204)
	b.post(t, "/organization", "", 404)
	b.post(t, "/placement", "", 200)
	b.post(t, "/publish", "", 400)
	req := httptest.NewRequestWithContext(t.Context(), "POST", srv.URL+"/publish", nil)
	req.Header.Set("Origin", srv.URL)
	req.Header.Set("X-CSRF-Token", b.csrf)
	req.Header.Set("X-Placement-Version", "7")
	req.AddCookie(b.cookie)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || calls != 2 {
		t.Fatal(w.Code, calls)
	}
	if _, _, err := newPublisherConsole(host, ssp, nil); err == nil {
		t.Fatal("empty")
	}
	if _, _, err := newPublisherConsole(host, ssp, []publisherSeat{{}}); err == nil {
		t.Fatal("invalid")
	}
}

func checkPublisherPage(t *testing.T, srv *httptest.Server, h http.Handler) {
	t.Helper()
	for _, path := range []string{"/", "/publisher.js", "/style.css", "/publisher.css", "/admin/v1", "/?x"} {
		req := httptest.NewRequestWithContext(t.Context(), "GET", srv.URL+path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if path == "/admin/v1" || path == "/?x" {
			if w.Code < 400 {
				t.Fatal(path)
			}
		} else if w.Code != 200 || w.Body.Len() == 0 {
			t.Fatal(path, w.Code)
		}
	}
}
