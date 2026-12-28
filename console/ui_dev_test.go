//go:build !consoleui

package main_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	console "github.com/songfei1983/open-ads/console"
)

func TestStaticRoot(t *testing.T) {
	dir := t.TempDir()
	for name, data := range map[string]string{"index.html": "fragment", "file.js": "content"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "outside")); err != nil {
		t.Fatal(err)
	}
	h := console.NewServer(dir)
	for path, want := range map[string]string{"/": "fragment", "/healthz": "ok", "/readyz": "ready", "/file.js": "content"} {
		w := request(t, h, "GET", path)
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatal(path, w.Code, w.Body)
		}
		if path == "/file.js" && (w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff") {
			t.Fatal(w.Header())
		}
	}
	for _, path := range []string{"/sub", "/outside", "/missing"} {
		if w := request(t, h, "GET", path); w.Code != 404 {
			t.Fatal(path, w.Code)
		}
	}
}

func TestMissingRoot(t *testing.T) {
	h := console.NewServer(filepath.Join(t.TempDir(), "missing"))
	if w := request(t, h, "GET", "/"); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if w := request(t, h, "GET", "/revision"); w.Code != 200 || !strings.Contains(w.Body.String(), `"error"`) {
		t.Fatal(w.Code, w.Body)
	}
}
