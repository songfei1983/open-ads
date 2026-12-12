package main_test

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	console "github.com/songfei1983/open-ads/console"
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
	handler := console.NewServer(web)
	for _, target := range []string{
		"/%2e%2e/outside/index.html", "/escape/index.html", "/escape/secret.txt",
	} {
		t.Run(target, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest("GET", target, nil))
			if response.Code == 200 || strings.Contains(response.Body.String(), "private-outside-marker") {
				t.Fatalf("web root escaped: status=%d body=%q", response.Code, response.Body.String())
			}
		})
	}
	for _, target := range []string{"/", "/app.js"} {
		t.Run(target, func(t *testing.T) {
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest("GET", target, nil))
			if response.Code != 200 || !strings.Contains(response.Body.String(), "public") {
				t.Fatalf("normal asset unavailable: status=%d", response.Code)
			}
		})
	}
}
