package render_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

const (
	testTenant  = "018f7a3b2c9d7e1fa3b4c5d6e7f89001"
	testAuction = "018f7a3b2c9d7e1fa3b4c5d6e7f89002"
)

func setup(t *testing.T) (*render.Renderer, *token.Codec, string) {
	t.Helper()
	root := t.TempDir()
	payload := []byte("fake-png-bytes")
	digest := sha256Hex(payload)
	dir := filepath.Join(root, testTenant, "assets", digest[0:2], digest[2:4])
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, digest), payload, 0o640); err != nil {
		t.Fatal(err)
	}
	codec, err := token.NewCodec([]byte(strings.Repeat("k", 32)), 1)
	if err != nil {
		t.Fatal(err)
	}
	store, err := render.NewReadStore(root)
	if err != nil {
		t.Fatal(err)
	}
	return &render.Renderer{Codec: codec, Store: store, TenantID: testTenant}, codec, digest
}

func sha256Hex(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func renderClaims(digest string) token.RenderClaims {
	return token.RenderClaims{
		TenantID: testTenant, PlacementID: "p", AuctionID: testAuction, BidID: "b", ImpID: "1",
		CreativeID: "c", AssetRef: "as:" + testTenant + ":" + digest, AssetSHA256: digest,
		MIMEType: "image/png", Width: 728, Height: 90, LandingURL: "https://publisher.test/landing",
		FrameAncestor: "https://publisher.test", ClickToken: "click-token", EventToken: "event-token",
		ExpiresAt: time.Now().Add(time.Minute),
	}
}

func TestRenderShellAndAsset(t *testing.T) {
	renderer, codec, digest := setup(t)
	claims := renderClaims(digest)
	raw, err := codec.Seal(token.AudienceRender, claims)
	if err != nil {
		t.Fatal(err)
	}
	shell := httptest.NewRecorder()
	renderer.Render(shell, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/render/v1/x", nil), raw)
	if shell.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", shell.Code)
	}
	body := shell.Body.String()
	csp := shell.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'nonce-") || !strings.Contains(csp, "frame-ancestors https://publisher.test") {
		t.Fatalf("missing CSP in shell: %s", csp)
	}
	if !strings.Contains(body, "<script nonce=") {
		t.Fatal("shell script must carry the CSP nonce")
	}
	if strings.Contains(body, "<img src=\"/render/v1/assets/"+digest) {
		t.Fatal("shell must reference the opaque token, not the asset ref")
	}
	if !strings.Contains(body, "/render/v1/assets/"+raw) {
		t.Fatal("shell must reference the signed asset endpoint")
	}
	asset := httptest.NewRecorder()
	renderer.Asset(asset, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/render/v1/assets/x", nil), raw)
	if asset.Code != http.StatusOK || asset.Body.String() != "fake-png-bytes" {
		t.Fatalf("unexpected asset response: %d %q", asset.Code, asset.Body.String())
	}
	if asset.Header().Get("Content-Type") != "image/png" || asset.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unsafe asset headers: %v", asset.Header())
	}
}

func TestRenderRejectsTamperedAsset(t *testing.T) {
	renderer, codec, digest := setup(t)
	raw, err := codec.Seal(token.AudienceRender, renderClaims(digest))
	if err != nil {
		t.Error(err)
	}
	path := filepath.Join(renderer.Store.RootForTest(), testTenant, "assets", digest[0:2], digest[2:4], digest)
	if err := os.WriteFile(path, []byte("tampered"), 0o640); err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	renderer.Asset(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/render/v1/assets/x", nil), raw)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "asset_tampered_detected") {
		t.Fatalf("expected tamper failure, got %d %s", response.Code, response.Body.String())
	}
}

func TestRenderRejectsWrongAudienceAndExpiry(t *testing.T) {
	renderer, codec, digest := setup(t)
	click, err := codec.Seal(token.AudienceClick, token.ClickClaims{TenantID: testTenant, ExpiresAt: time.Now().Add(time.Minute)})
	if err != nil {
		t.Error(err)
	}
	response := httptest.NewRecorder()
	renderer.Render(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/render/v1/x", nil), click)
	if response.Code != http.StatusNotFound {
		t.Fatalf("expected audience mismatch rejection, got %d", response.Code)
	}
	claims := renderClaims(digest)
	claims.ExpiresAt = time.Now().Add(-time.Second)
	expired, err := codec.Seal(token.AudienceRender, claims)
	if err != nil {
		t.Error(err)
	}
	response = httptest.NewRecorder()
	renderer.Render(response, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/render/v1/x", nil), expired)
	if response.Code != http.StatusNotFound {
		t.Fatalf("expected expired token rejection, got %d", response.Code)
	}
}

func TestClickRedirectsWithoutClientControlledURL(t *testing.T) {
	renderer, codec, _ := setup(t)
	raw, err := codec.Seal(token.AudienceClick, token.ClickClaims{TenantID: testTenant,
		LandingURL: "https://publisher.test/landing", ExpiresAt: time.Now().Add(time.Minute)})
	if err != nil {
		t.Error(err)
	}
	recorder := httptest.NewRecorder()
	renderer.Click(recorder, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/click/v1/x?redirect=https://evil.test", nil), raw)
	response := recorder.Result()
	defer func() {
		if err := response.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	if response.StatusCode != http.StatusFound {
		t.Fatalf("expected redirect, got %d", response.StatusCode)
	}
	location := response.Header.Get("Location")
	if location != "https://publisher.test/landing" {
		t.Fatalf("click must ignore client redirect parameters: %s", location)
	}
	if _, err := io.Copy(io.Discard, response.Body); err != nil {
		t.Error(err)
	}
}

type clickStub struct{ calls int }

func (s *clickStub) RecordClick(ctx context.Context, a, b, i, ref string) (string, bool, error) {
	s.calls++
	if s.calls > 1 {
		return "", false, context.DeadlineExceeded
	}
	return ref, false, nil
}

func TestClickMeasurement(t *testing.T) {
	r, c, _ := setup(t)
	store := &clickStub{}
	r.Clicks = store
	const landing = "https://publisher.test/landing?a=1#offer"
	raw, err := c.Seal(token.AudienceClick, token.ClickClaims{TenantID: testTenant, AuctionID: testAuction, BidID: "b", ImpID: "1", Ref: testAuction, LandingURL: landing, ExpiresAt: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, target string }{
		{"HEAD", landing}, {"GET", "https://publisher.test/landing?a=1&oa_click=" + testAuction + "#offer"}, {"GET", landing},
	} {
		w := httptest.NewRecorder()
		r.Click(w, httptest.NewRequestWithContext(t.Context(), tc.method, "/click/v1/test?oa_click=fake", nil), raw)
		if w.Code != 302 || w.Header().Get("Location") != tc.target {
			t.Fatalf("%d %v", w.Code, w.Header())
		}
	}
	if store.calls != 2 {
		t.Fatal(store.calls)
	}
}

func TestShellOutputContexts(t *testing.T) {
	r, codec, digest := setup(t)
	c := renderClaims(digest)
	c.EventToken = "x\n</script><b>unexpected</b>"
	c.ClickToken = `x" title="unexpected`
	c.FrameAncestor = ""
	raw, err := codec.Seal(token.AudienceRender, c)
	if err != nil {
		t.Fatal(err)
	}
	previous := ""
	for range 2 {
		w := httptest.NewRecorder()
		r.Render(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), raw)
		body := w.Body.String()
		csp := w.Header().Get("Content-Security-Policy")
		_, tail, ok := strings.Cut(csp, "script-src 'nonce-")
		nonce, _, _ := strings.Cut(tail, "'")
		if !ok || nonce == "" || nonce == previous || strings.Count(body, `nonce="`+nonce+`"`) != 2 || !strings.HasSuffix(csp, "frame-ancestors *") {
			t.Fatal("expected fresh matching script and style nonces and default frame policy")
		}
		previous = nonce
		if strings.Count(body, "</script>") != 1 || !strings.Contains(body, `event_token:"x\n\u003c/script\u003e`) || !strings.Contains(body, `href="/click/v1/x&#34; title=&#34;unexpected"`) {
			t.Fatal("unsafe inline script or link encoding")
		}
	}
}

func TestAssetDenials(t *testing.T) {
	r, codec, digest := setup(t)
	for _, tc := range []struct {
		name   string
		change func(*token.RenderClaims)
		status int
	}{
		{"wrong tenant", func(c *token.RenderClaims) { c.TenantID = "other" }, 404},
		{"expired", func(c *token.RenderClaims) { c.ExpiresAt = time.Time{} }, 404},
		{"active content", func(c *token.RenderClaims) { c.MIMEType = "image/svg+xml" }, 503},
		{"invalid reference", func(c *token.RenderClaims) { c.AssetRef = "../bad" }, 503},
		{"digest mismatch", func(c *token.RenderClaims) { c.AssetSHA256 = strings.Repeat("0", 64) }, 503},
		{"missing file", func(c *token.RenderClaims) { *c = renderClaims(strings.Repeat("0", 64)) }, 503},
		{"unconfigured", func(_ *token.RenderClaims) { r.Store = nil }, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := r.Store
			defer func() { r.Store = store }()
			c := renderClaims(digest)
			tc.change(&c)
			raw, err := codec.Seal(token.AudienceRender, c)
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			r.Asset(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), raw)
			if w.Code != tc.status || w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/json") || strings.Contains(w.Body.String(), "fake-png-bytes") {
				t.Fatalf("unsafe denial %d %q", w.Code, w.Body.String())
			}
		})
	}
}

func TestClickRejectsInvalidClaims(t *testing.T) {
	r, codec, _ := setup(t)
	valid := token.ClickClaims{TenantID: testTenant, LandingURL: "https://example.test", ExpiresAt: time.Now().Add(time.Hour)}
	for _, change := range []func(*token.ClickClaims){
		func(c *token.ClickClaims) { c.TenantID = "other" },
		func(c *token.ClickClaims) { c.ExpiresAt = time.Time{} },
		func(c *token.ClickClaims) { c.LandingURL = "" },
	} {
		c := valid
		change(&c)
		raw, err := codec.Seal(token.AudienceClick, c)
		if err != nil {
			t.Fatal(err)
		}
		for _, value := range []string{raw, "!"} {
			w := httptest.NewRecorder()
			r.Click(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), value)
			if w.Code != 404 || w.Header().Get("Location") != "" {
				t.Fatal("invalid click must not redirect")
			}
		}
	}
}
