//go:build consoleui

package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestBundledUI(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"local-performance.json", "app.js", "console.js", "ssp-live.js", "styles.css"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := NewServer(dir)
	get := func(path string, code int) *httptest.ResponseRecorder {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
		if w.Code != code {
			t.Fatalf("%s: got %d, want %d", path, w.Code, code)
		}
		return w
	}
	if body := get("/local-performance.json", 200).Body.String(); body != "{}" {
		t.Fatalf("unexpected performance data %q", body)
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
	checkBundledRoutes(t, get, index)
}

func checkBundledRoutes(t *testing.T, get func(string, int) *httptest.ResponseRecorder, index string) {
	t.Helper()
	assets := regexp.MustCompile(`/ui/assets/[^"]+\.(js|css)`).FindAllString(index, -1)
	if len(assets) < 2 {
		t.Fatal("missing assets")
	}
	for _, a := range assets {
		if !strings.Contains(get(a, 200).Header().Get("Cache-Control"), "immutable") {
			t.Fatal(a)
		}
	}
	for _, p := range []string{"/ui/assets/missing.js", "/ui/api/ssp", "/ui/unknown", "/api/missing", "/app.js", "/console.js", "/ssp-live.js", "/styles.css"} {
		get(p, 404)
	}
	for _, p := range []string{"/healthz", "/readyz", "/revision"} {
		get(p, 200)
	}

	for path, dest := range map[string]string{"/": "/ui/test", "/index.html?mode=live": "/ui/test?mode=live", "/ledger.html?view=spend": "/ui/ledger?view=spend", "/ssp.html": "/ui/ssp", "/dmp.html": "/ui/dmp", "/dsp.html": "/ui/dsp", "/performance.html": "/ui/performance"} {
		r := get(path, 307)
		if r.Header().Get("Location") != dest || r.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(path, r.Header())
		}
	}
	if len(uiRevision) != 64 || !strings.Contains(get("/revision", 200).Body.String(), uiRevision) {
		t.Fatal("missing UI build fingerprint")
	}
}
