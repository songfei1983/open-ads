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

func TestDraftProxy(t *testing.T) {
	host := "localhost"
	seat := draftSeat{rbac.ID{1}, "agency_operator", strings.Repeat("a", 40), time.Now().Add(time.Hour)}
	key := strings.Repeat("b", 32)
	dsp := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+seat.Bearer || r.Header.Get("Cookie") != "" {
			t.Error("headers")
		}
		path := "/admin/v2/advertisers/01000000000000000000000000000000/campaigns"
		if r.Method == "POST" {
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != `{"starts_at":"2027-01-01T00:00:00Z"}` || r.Header.Get("Idempotency-Key") != key {
				t.Error("payload")
			}
		} else {
			path += "/" + key
		}
		if r.URL.Path != path {
			t.Error("scope")
		}
		w.WriteHeader(200)
	})
	h, keys, err := newDraftConsole(host, dsp, []draftSeat{seat})
	if err != nil {
		t.Fatal(err)
	}
	login := httptest.NewRequestWithContext(t.Context(), "POST", "https://localhost/session", nil)
	login.Header.Set("Origin", "https://localhost")
	login.Header.Set("X-Login-Ticket", keys[0])
	w := httptest.NewRecorder()
	h.ServeHTTP(w, login)
	if w.Code != 204 || w.Header().Get("X-Workspace") != "agency_operator" {
		t.Fatal("login")
	}
	for path, status := range map[string]int{"/draft": 200, "/draft/create": 200, "/publish": 404} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "https://localhost"+path, nil)
		r.Header.Set("Origin", "https://localhost")
		r.AddCookie(w.Result().Cookies()[0])
		r.Header.Set("X-CSRF-Token", w.Header().Get("X-CSRF-Token"))
		if status == 200 {
			bad := httptest.NewRecorder()
			h.ServeHTTP(bad, r)
			if bad.Code != 400 {
				t.Fatal("missing fields")
			}
		}
		r.Header.Set("X-Draft-ID", key)
		r.Header.Set("Idempotency-Key", key)
		r.Header.Set("X-Start", "2027-01-01T00:00:00Z")
		got := httptest.NewRecorder()
		h.ServeHTTP(got, r)
		if got.Code != status {
			t.Fatal(path, got.Code)
		}
	}
}
func TestDraftConfig(t *testing.T) {
	dsp := http.NotFoundHandler()
	seat := draftSeat{rbac.ID{1}, "admin", strings.Repeat("a", 40), time.Now().Add(time.Hour)}
	for _, seats := range [][]draftSeat{nil, {{}}, {seat}} {
		if _, _, err := newDraftConsole("localhost", dsp, seats); err == nil {
			t.Fatal("invalid grant")
		}
	}
}

func TestPrivatePublication(t *testing.T) {
	id := strings.Repeat("a", 32)
	grant := browserGrant{campaigns: "/admin/v2/advertisers/" + id + "/campaigns", role: "agency_operator", bearer: "private"}
	c := syntheticConsole{publicationMode: true, dsp: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private" || r.Header.Get("Idempotency-Key") != id || r.Header.Get("Cookie") != "" {
			t.Error("credential boundary")
		}
		if r.ContentLength == 0 && r.Header.Get("If-Match") != `"1"` {
			t.Error("version")
		}
		w.WriteHeader(202)
	})}
	for _, tc := range []struct {
		path, body string
		want       int
	}{
		{"upload", "data", 202}, {"publish", "", 202}, {"receipt", "", 202}, {"approved", "", 404}, {"upload", "", 413}, {"publish", "data", 400},
	} {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/private/"+tc.path, strings.NewReader(tc.body))
		for _, key := range []string{"X-Asset-ID", "X-Draft-ID", "Idempotency-Key"} {
			r.Header.Set(key, id)
		}
		w := httptest.NewRecorder()
		c.draft(w, r, grant)
		if w.Code != tc.want {
			t.Fatal(tc, w.Code)
		}
	}
}
