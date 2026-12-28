package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStaticFilesCannotEscapeWebRoot(t *testing.T) {
	base := t.TempDir()
	web := filepath.Join(base, "web")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{web, outside} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{
		filepath.Join(web, "index.html"):     "<body>public</body>",
		filepath.Join(web, "app.js"):         "public-script",
		filepath.Join(outside, "index.html"): "<body>private-outside-marker</body>",
		filepath.Join(outside, "secret.txt"): "private-outside-marker",
	} {
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(web, "escape")); err != nil {
		t.Fatal(err)
	}
	handler := &staticHandler{webDir: web}
	for _, target := range []string{
		"/%2e%2e/outside/index.html", "/escape/index.html", "/escape/secret.txt",
	} {
		t.Run(target, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), "GET", target, nil))
			if response.Code == 200 || strings.Contains(response.Body.String(), "private-outside-marker") {
				t.Fatalf("web root escaped: status=%d body=%q", response.Code, response.Body.String())
			}
		})
	}
	for _, target := range []string{"/", "/app.js"} {
		t.Run(target, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequestWithContext(t.Context(), "GET", target, nil))
			if response.Code != 200 || !strings.Contains(response.Body.String(), "public") {
				t.Fatalf("normal asset unavailable: status=%d", response.Code)
			}
		})
	}
}

func TestRuntimeSnapshotIsConfinedAndReplaceable(t *testing.T) {
	base := t.TempDir()
	web := filepath.Join(base, "web")
	if err := os.Mkdir(web, 0700); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(web, "local-performance.json")
	outside := filepath.Join(base, "private.json")
	if err := os.WriteFile(outside, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, snapshot); err != nil {
		t.Fatal(err)
	}
	handler := NewServer(web)
	read := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), "GET", path, nil))
		return w
	}
	if r := read("/local-performance.json"); r.Code != 404 || strings.Contains(r.Body.String(), "private") {
		t.Fatal("escaped snapshot")
	}
	before := read("/revision").Body.String()
	replacement := filepath.Join(web, "replacement")
	if err := os.WriteFile(replacement, []byte("[]"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, snapshot); err != nil {
		t.Fatal(err)
	}
	if r := read("/local-performance.json"); r.Code != 200 || r.Body.String() != "[]" || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("snapshot unavailable")
	}
	if read("/revision").Body.String() == before {
		t.Fatal("snapshot change not detected")
	}
}
