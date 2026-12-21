//go:build consoleui

package main

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestBundledUI(t *testing.T) {
	h := NewServer("web")
	get := func(path string, code int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != code {
			t.Fatalf("%s: got %d, want %d", path, w.Code, code)
		}
		return w
	}
	index := get("/ui/", 200).Body.String()
	if !strings.Contains(index, "id=\"root\"") || get("/ui/overview", 200).Body.String() != index {
		t.Fatal("invalid UI entry")
	}
	for _, route := range []string{"/ui/ssp", "/ui/dsp", "/ui/dmp", "/ui/ledger?view=payable", "/ui/performance"} {
		ssp := get(route, 200)
		if ssp.Body.String() != index || strings.Contains(ssp.Header().Get("Content-Security-Policy"), "frame-src") {
			t.Fatal("invalid admin shell or sandbox policy", route)
		}
	}
	portal := get("/ui/test?mode=live", 200)
	if portal.Body.String() != index || !strings.Contains(portal.Header().Get("Content-Security-Policy"), "frame-src https:") || strings.Contains(get("/ui/", 200).Header().Get("Content-Security-Policy"), "frame-src") {
		t.Fatal("sandbox policy must be specific to the portal")
	}
	assets := regexp.MustCompile(`/ui/assets/[^"]+\.(js|css)`).FindAllString(index, -1)
	if len(assets) < 2 {
		t.Fatal("missing assets")
	}
	for _, a := range assets {
		if !strings.Contains(get(a, 200).Header().Get("Cache-Control"), "immutable") {
			t.Fatal(a)
		}
	}
	for _, p := range []string{"/ui/assets/missing.js", "/ui/api/ssp", "/ui/unknown", "/api/missing"} {
		get(p, 404)
	}
	for _, p := range []string{"/", "/ledger.html?view=payable", "/healthz", "/readyz", "/revision"} {
		get(p, 200)
	}
}
