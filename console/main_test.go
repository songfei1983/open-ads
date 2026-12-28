package main_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	console "github.com/songfei1983/open-ads/console"
)

// webDir resolves the console/web directory regardless of the test working
// directory: the package tests run with cwd equal to the console folder, but
// tooling may start elsewhere in the module tree.
func webDir(t *testing.T) string {
	t.Helper()
	if _, err := os.Stat(filepath.Join("web", "index.html")); err == nil {
		return "web"
	}
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		dir = filepath.Dir(dir)
		if _, err := os.Stat(filepath.Join(dir, "console", "web", "index.html")); err == nil {
			return filepath.Join(dir, "console", "web")
		}
	}
	t.Skip("console/web not resolvable from this working directory")
	return ""
}

func newConsoleServer(t *testing.T) *httptest.Server {
	t.Helper()
	dir := webDir(t)
	ts := httptest.NewServer(console.NewServer(dir))
	t.Cleanup(ts.Close)
	return ts
}

func TestRevisionStableWhileUnchanged(t *testing.T) {
	ts := newConsoleServer(t)
	client := ts.Client()

	read := func() string {
		resp, err := testGet(t, client, ts.URL+"/revision")
		if err != nil {
			t.Fatal(err)
		}
		defer closeBody(t, resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("revision endpoint: %d", resp.StatusCode)
		}
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	first := read()
	second := read()
	if first != second {
		t.Fatalf("revision moved without changes:\n%s\n%s", first, second)
	}
	if !strings.Contains(first, `"files":`) {
		t.Fatalf("revision payload missing the file count: %s", first)
	}
}

func TestIndexEmbedsWatcher(t *testing.T) {
	ts := newConsoleServer(t)
	resp, err := testGet(t, ts.Client(), ts.URL+"/")
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp.Body)
	html, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Request.URL.Path == "/ui/test" {
		if !strings.Contains(string(html), `id="root"`) {
			t.Fatal("missing embedded portal")
		}
		return
	}
	if !strings.Contains(string(html), `fetch("/revision"`) {
		t.Fatalf("index.html does not embed the revision watcher")
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("index content type wrong: %s", ct)
	}
}

func TestRevisionMovesOnEdit(t *testing.T) {
	dir := webDir(t)
	ts := newConsoleServer(t)
	client := ts.Client()

	revision := func() string {
		resp, err := testGet(t, client, ts.URL+"/revision")
		if err != nil {
			t.Fatal(err)
		}
		defer closeBody(t, resp.Body)
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}

	before := revision()
	scratch := filepath.Join(dir, "scratch.tmp")
	if err := os.WriteFile(scratch, []byte("x"), 0o644); err != nil {
		t.Skipf("cannot write scratch file: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Remove(scratch); err != nil {
			t.Error(err)
		}
	})
	// mtime granularity can be low on macOS; nudge until it moves.
	for attempts := 0; attempts < 20; attempts++ {
		if revision() != before {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("revision did not move after an edit: %s", before)
}

// newDSPAdminStub answers the admin requests the console is allowed to make
// and records what it saw, so the proxy contract can be asserted exactly.
func newDSPAdminStub(t *testing.T, recorded *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*recorded = append(*recorded, r.Method+" "+r.URL.Path+" auth="+r.Header.Get("Authorization"))
		if r.URL.Path == "/admin/v1/error" {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnprocessableEntity)
			if _, err := w.Write([]byte(`{"code":"business_rule_violation","message":"invalid"}`)); err != nil {
				t.Error(err)
			}
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if _, err := w.Write([]byte(`{"ok":true}`)); err != nil {
			t.Error(err)
		}
	}))
}

func proxyClient(t *testing.T, env map[string]string) (*http.Client, string) {
	t.Helper()
	dir := webDir(t)
	for key, value := range env {
		t.Setenv(key, value)
	}
	// NewServer reads the env once, so build a fresh server per client.
	ts := httptest.NewServer(console.NewServer(dir))
	t.Cleanup(ts.Close)
	client := ts.Client()
	return client, ts.URL
}

func TestDSPAdminProxyInjectsTokenAndRewritesPath(t *testing.T) {
	var recorded []string
	stub := newDSPAdminStub(t, &recorded)
	client, baseURL := proxyClient(t, map[string]string{
		"DSP_ADMIN_URL":   stub.URL,
		"DSP_ADMIN_TOKEN": "secret-token",
	})

	resp, err := testGet(t, client, baseURL+"/api/dsp/admin/v1/campaigns")
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("proxied admin call: %d", resp.StatusCode)
	}
	if len(recorded) != 1 || recorded[0] != "GET /admin/v1/campaigns auth=Bearer secret-token" {
		t.Fatalf("unexpected upstream call: %v", recorded)
	}
}

func TestDSPAdminProxyRejectsNonAdminPathsAndMethods(t *testing.T) {
	var recorded []string
	stub := newDSPAdminStub(t, &recorded)
	client, baseURL := proxyClient(t, map[string]string{
		"DSP_ADMIN_URL":   stub.URL,
		"DSP_ADMIN_TOKEN": "secret-token",
	})

	resp, err := testGet(t, client, baseURL+"/api/dsp/openrtb2/bid")
	if err != nil {
		t.Fatal(err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Error(err)
	}
	if resp.StatusCode != 404 {
		t.Fatalf("non-admin path should be 404, got %d", resp.StatusCode)
	}

	request, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, baseURL+"/api/dsp/admin/v1/campaigns/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	deleteResp, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := deleteResp.Body.Close(); err != nil {
		t.Error(err)
	}
	if deleteResp.StatusCode != 405 {
		t.Fatalf("DELETE should be 405, got %d", deleteResp.StatusCode)
	}
	if len(recorded) != 0 {
		t.Fatalf("requests leaked to upstream: %v", recorded)
	}
}

func TestDSPAdminProxyRequiresToken(t *testing.T) {
	client, baseURL := proxyClient(t, map[string]string{"DSP_ADMIN_TOKEN": ""})
	resp, err := testGet(t, client, baseURL+"/api/dsp/admin/v1/campaigns")
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp.Body)
	if resp.StatusCode != 503 {
		t.Fatalf("missing token should be 503, got %d", resp.StatusCode)
	}
}

// newDMPStub answers the DMP paths the console may reach.
func newDMPStub(t *testing.T, recorded *[]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*recorded = append(*recorded, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if _, err := w.Write([]byte(`[]`)); err != nil {
			t.Error(err)
		}
	}))
}

func TestDMPProxyAllowsOnlyOperatorPaths(t *testing.T) {
	var recorded []string
	stub := newDMPStub(t, &recorded)
	for key, value := range map[string]string{
		"DMP_ADMIN_URL":   stub.URL,
		"DMP_ADMIN_TOKEN": "dmp-admin-token-0123456789abcdef",
	} {
		t.Setenv(key, value)
	}
	dir := webDir(t)
	ts := httptest.NewServer(console.NewServer(dir))
	t.Cleanup(ts.Close)
	client := ts.Client()

	allowed := []string{
		"/api/dmp/admin/v1/providers",
		"/api/dmp/internal/v1/snapshots",
		"/api/dmp/internal/v1/identity-revocations",
		"/api/dmp/internal/v1/retention:policy",
	}
	for _, path := range allowed {
		checkGetStatus(t, client, ts.URL+path, http.StatusOK)
	}
	if len(recorded) != len(allowed) {
		t.Fatalf("unexpected upstream calls: %v", recorded)
	}

	// The console must never reach resolve, health probes or unknown paths.
	for _, path := range []string{"/api/dmp/internal/v1/audiences:resolve", "/api/dmp/readyz", "/api/dmp/admin/v2/unknown"} {
		checkGetStatus(t, client, ts.URL+path, http.StatusNotFound)
	}
	if len(recorded) != len(allowed) {
		t.Fatalf("blocked paths leaked upstream: %v", recorded)
	}

	request, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, ts.URL+"/api/dmp/admin/v1/providers/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Error(err)
	}
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE should be 405, got %d", response.StatusCode)
	}
}

func TestDMPProxyRequiresToken(t *testing.T) {
	t.Setenv("DMP_ADMIN_TOKEN", "")
	dir := webDir(t)
	ts := httptest.NewServer(console.NewServer(dir))
	t.Cleanup(ts.Close)
	resp, err := testGet(t, ts.Client(), ts.URL+"/api/dmp/admin/v1/providers")
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("missing DMP token should be 503, got %d", resp.StatusCode)
	}
}

func TestSSPProxyInjectsTokenAndOnlyAllowsAdminPaths(t *testing.T) {
	var recorded []string
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorded = append(recorded, r.Method+" "+r.URL.Path+" auth="+maskAuth(r.Header.Get("Authorization")))
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		if _, err := w.Write([]byte(`{"ok":true}`)); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(stub.Close)
	client, baseURL := proxyClient(t, map[string]string{
		"SSP_ADMIN_URL":   stub.URL,
		"SSP_ADMIN_TOKEN": "ssp-secret-token",
	})

	resp, err := testGet(t, client, baseURL+"/api/ssp/admin/v1/publishers")
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxied admin call: %d", resp.StatusCode)
	}
	if len(recorded) != 1 || recorded[0] != "GET /admin/v1/publishers auth=******" {
		t.Fatalf("unexpected upstream call: %v", recorded)
	}

	nonAdmin, err := testGet(t, client, baseURL+"/api/ssp/openrtb2/auction")
	if err != nil {
		t.Fatal(err)
	}
	if err := nonAdmin.Body.Close(); err != nil {
		t.Error(err)
	}
	if nonAdmin.StatusCode != http.StatusNotFound {
		t.Fatalf("non-admin path should be 404, got %d", nonAdmin.StatusCode)
	}

	request, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, baseURL+"/api/ssp/admin/v1/publishers/x", nil)
	if err != nil {
		t.Fatal(err)
	}
	deleteResp, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := deleteResp.Body.Close(); err != nil {
		t.Error(err)
	}
	if deleteResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("DELETE should be 405, got %d", deleteResp.StatusCode)
	}
	if len(recorded) != 1 {
		t.Fatalf("rejected requests leaked to upstream: %v", recorded)
	}
}

func TestSSPProxyRequiresToken(t *testing.T) {
	client, baseURL := proxyClient(t, map[string]string{"SSP_ADMIN_TOKEN": ""})
	resp, err := testGet(t, client, baseURL+"/api/ssp/admin/v1/publishers")
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("missing token should be 503, got %d", resp.StatusCode)
	}
}

func maskAuth(value string) string {
	if value == "" {
		return ""
	}
	return "******"
}

func testGet(t *testing.T, client *http.Client, url string) (*http.Response, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	return client.Do(req)
}
func closeBody(t *testing.T, body io.Closer) {
	t.Helper()
	if err := body.Close(); err != nil {
		t.Error(err)
	}
}

func checkGetStatus(t *testing.T, client *http.Client, url string, want int) {
	t.Helper()
	resp, err := testGet(t, client, url)
	if err != nil {
		t.Fatal(err)
	}
	defer closeBody(t, resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("%s returned %d, want %d", url, resp.StatusCode, want)
	}
}

func request(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, nil)
	r.Header.Set("Cookie", "session=private")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestProxyFailures(t *testing.T) {
	for _, service := range []string{"DSP", "SSP", "DMP"} {
		t.Setenv(service+"_ADMIN_URL", "unsupported://example.invalid")
		t.Setenv(service+"_ADMIN_TOKEN", "private-token")
	}
	h := console.NewServer(t.TempDir())
	for _, service := range []string{"dsp", "ssp", "dmp"} {
		w := request(t, h, "GET", "/api/"+service+"/admin/v1/providers")
		if w.Code != 502 || !strings.Contains(w.Body.String(), "unreachable") || strings.Contains(w.Body.String(), "private-token") {
			t.Fatal(service, w.Code, w.Body)
		}
	}
	t.Setenv("SSP_ADMIN_URL", "missing-host")
	if w := request(t, console.NewServer(t.TempDir()), "POST", "/api/video-impressions"); w.Code != 503 {
		t.Fatal(w.Code)
	}
}

func TestVideoProxy(t *testing.T) {
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sdk/v1/impressions" || r.Method != "POST" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected impression request")
		}
		w.WriteHeader(204)
	}))
	defer stub.Close()
	t.Setenv("SSP_ADMIN_URL", stub.URL)
	if w := request(t, console.NewServer(t.TempDir()), "POST", "/api/video-impressions"); w.Code != 204 {
		t.Fatal(w.Code)
	}
}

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
