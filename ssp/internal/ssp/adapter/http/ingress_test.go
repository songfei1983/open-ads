package http_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
	adapterHTTP "github.com/songfei1983/open-ads/ssp/internal/ssp/adapter/http"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
)

const (
	sdkPath         = "/sdk/v1/ad-requests"
	supplyPath      = "/openrtb2/auction"
	eventPath       = "/internal/v1/supply/impressions"
	publisherOrigin = "https://publisher.test"
	sdkInput        = `{"placement_id":"` + testPlacement + `","slot":{"width":728,"height":90},"page":{"origin":"https://publisher.test"},"consent":{"value":"test"}}`
)

func serveIngress(t *testing.T, s *adapterHTTP.Server, r *http.Request, status int, fragment string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	if w.Code != status || !strings.Contains(w.Body.String(), fragment) || strings.Contains(w.Body.String(), supplySecret) {
		t.Fatalf("%s %s: got %d %.250s, want %d %q", r.Method, r.URL.Path, w.Code, w.Body.String(), status, fragment)
	}
	return w
}

func TestIngressRejectsBeforeBidding(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	for _, tc := range []struct {
		path, body, origin string
		status             int
		code               string
	}{
		{sdkPath, "{}", "", 400, "invalid_request"},
		{sdkPath, sdkInput + "{}", "", 400, "invalid_request"},
		{sdkPath, `{"unknown":1}`, "", 400, "invalid_request"},
		{sdkPath, strings.ReplaceAll(sdkInput, testPlacement, "missing"), "", 404, "placement_not_found"},
		{sdkPath, strings.ReplaceAll(sdkInput, "728", "729"), "", 400, "invalid_request"},
		{sdkPath, sdkInput, "https://evil.test", 403, "origin_not_allowed"},
		{supplyPath, "{}", "", 400, "invalid_request"},
		{supplyPath, strings.Repeat("x", 256<<10+1), "", 400, "invalid_request"},
		{supplyPath, strings.ReplaceAll(signedSupplyBody, testPlacement, "unknown"), "", 400, "invalid_request"},
		{supplyPath, strings.ReplaceAll(signedSupplyBody, "banner", "video"), "", 400, "invalid_request"},
		{supplyPath, strings.ReplaceAll(signedSupplyBody, "publisher.test", "publisher.test.evil"), "", 403, "supply_mismatch"},
		{supplyPath, signedSupplyBody, "https://evil.test", 403, "origin_not_allowed"},
		{supplyPath, strings.ReplaceAll(signedSupplyBody, `"tmax"`, `"cur":["EUR"],"tmax"`), "", 400, "invalid_request"},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, tc.path, strings.NewReader(tc.body))
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("Authorization", "Bearer "+supplySecret)
		w := serveIngress(t, h.server, r, tc.status, tc.code)
		if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Access-Control-Allow-Origin") != "" {
			t.Fatal(w.Header())
		}
	}
	if h.bidCalls.Load() != 0 || h.dmpCalls.Load() != 0 {
		t.Fatal("rejected request reached bidder or audience resolver")
	}
}

func TestSupplyReportAuthentication(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	h.cfg.RequireSupplySignature = true
	h.cfg.RequestSignatureTTL = time.Minute
	request := func(body string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "http://ssp.test"+eventPath, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+supplySecret)
		return r
	}
	r := request("{}")
	r.Header.Set("X-Supply-Key", "wrong")
	serveIngress(t, h.server, r, 401, "unauthenticated")
	serveIngress(t, h.server, request(strings.Repeat("x", 64<<10+1)), 400, "invalid_request")
	serveIngress(t, h.server, request("{}"), 401, "signature_required")
	expired := request("{}")
	if err := requestauth.SignRequest(expired, []byte("{}"), []byte(supplySecret), time.Now().Add(-2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	serveIngress(t, h.server, expired, 401, "signature_expired")
	signed := request("{}")
	if err := requestauth.SignRequest(signed, []byte("{}"), []byte(supplySecret), time.Now()); err != nil {
		t.Fatal(err)
	}
	_, network, err := net.ParseCIDR("127.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	h.cfg.SupplyAllowedCIDRs = []*net.IPNet{network}
	signed.Header.Set("X-Forwarded-For", "127.0.0.1")
	serveIngress(t, h.server, signed, 403, "source_ip_not_allowed")
	for _, want := range []struct {
		status int
		code   string
	}{{503, "rejected"}, {401, "signature_replayed"}} {
		next := request("{}")
		next.RemoteAddr = "127.0.0.1:1234"
		next.Header = signed.Header.Clone()
		serveIngress(t, h.server, next, want.status, want.code)
	}
}

func TestBrowserModulesAndPreflight(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	for _, name := range []string{"openads-sdk.js", "openads-tag.js", "openads-video.js"} {
		source, err := os.ReadFile("sdk/" + name)
		if err != nil {
			t.Fatal(err)
		}
		w := serveIngress(t, h.server, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/sdk/v1/"+name, nil), 200, "")
		if w.Body.String() != string(source) || w.Header().Get("Access-Control-Allow-Origin") != "*" || w.Header().Get("X-Content-Type-Options") != "nosniff" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatal(name)
		}
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodOptions, sdkPath, nil)
	r.Header.Set("Origin", publisherOrigin)
	w := serveIngress(t, h.server, r, 204, "")
	if w.Header().Get("Access-Control-Allow-Origin") != publisherOrigin || w.Header().Get("Vary") != "Origin" || w.Header().Get("Access-Control-Allow-Methods") != "POST, OPTIONS" {
		t.Fatal(w.Header())
	}
	serveIngress(t, h.server, httptest.NewRequestWithContext(t.Context(), http.MethodGet, sdkPath, nil), 405, "invalid_request")
	for _, body := range []string{"{}", strings.Repeat(" ", 1025) + "{}"} {
		serveIngress(t, h.server, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/sdk/v1/traces", strings.NewReader(body)), 400, "")
	}
}

func TestUnconfiguredRoutesFailClosed(t *testing.T) {
	s := adapterHTTP.NewServer(&config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for path, code := range map[string]string{"/admin/v1/status": "admin_unavailable", "/internal/v1/status": "internal_unavailable", "/render/v1/bad": "renderer_unavailable", "/render/v1/assets/bad": "renderer_unavailable", "/click/v1/bad": "renderer_unavailable"} {
		serveIngress(t, s, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil), 503, code)
	}
	for _, path := range []string{eventPath, "/sdk/v1/impressions"} {
		serveIngress(t, s, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, nil), 503, "rejected")
	}
	serveIngress(t, s, httptest.NewRequestWithContext(t.Context(), http.MethodPost, supplyPath, nil), 503, "config_unavailable")
}

type nonceBackend struct {
	t     *testing.T
	calls int
}

func (n *nonceBackend) Do(ctx context.Context, args ...string) (any, error) {
	n.calls++
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > 300*time.Millisecond || strings.Join(args, " ") != "SET ssp:nonce:partner:endpoint:nonce 1 NX PX 60000" {
		n.t.Fatal(args)
	}
	switch n.calls {
	case 1:
		return "OK", nil
	case 2:
		return nil, nil
	default:
		return nil, errors.New("offline")
	}
}

func TestPartnerReplayDuringStoreFailure(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	h.cfg.RequestSignatureTTL = time.Minute
	h.server.SetSharedValkey(&nonceBackend{t: t})
	now := time.Now()
	for i, want := range []bool{true, false, true, false, true} {
		if got := h.server.ConsumePartnerNonce(t.Context(), "endpoint", "nonce", now.Add(time.Duration(i)*30*time.Second)); got != want {
			t.Fatalf("attempt %d accepted=%v", i, got)
		}
	}
}

type exhaustedBucket struct{ keys []string }

func (b *exhaustedBucket) Do(_ context.Context, args ...string) (any, error) {
	b.keys = append(b.keys, args[3])
	return int64(0), nil
}

func TestSharedLimitPrecedesResolutionAndBid(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	bucket := &exhaustedBucket{}
	h.cfg.ClientRateLimit = 1
	h.server.SetSharedValkey(bucket)
	for path, body := range map[string]string{sdkPath: sdkInput, supplyPath: signedSupplyBody} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader(body))
		r.Header.Set("X-Supply-Key", supplySecret)
		w := serveIngress(t, h.server, r, 429, "rate_limited")
		if w.Header().Get("Retry-After") != "1" {
			t.Fatal(w.Header())
		}
	}
	if len(bucket.keys) != 2 || !slices.Contains(bucket.keys, "ssp:rate:supply:"+testSupply) || !slices.Contains(bucket.keys, "ssp:rate:client:"+testPlacement) || h.bidCalls.Load() != 0 || h.dmpCalls.Load() != 0 {
		t.Fatal(bucket.keys)
	}
}

func TestCancelledSDKResolutionFailsClosed(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, sdkPath, strings.NewReader(sdkInput))
	serveIngress(t, h.server, r, 200, "no_fill")
	if h.bidCalls.Load() != 0 || h.dmpCalls.Load() != 0 {
		t.Fatal("cancelled request reached downstream")
	}
}

func TestConfiguredRouteIsolation(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	h.server.SetAdminHandler(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("private reason") }))
	h.server.SetInternalHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	w := serveIngress(t, h.server, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/admin/v1/status", nil), 500, "internal_error")
	if strings.Contains(w.Body.String(), "private reason") {
		t.Fatal("panic leaked")
	}
	serveIngress(t, h.server, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/internal/v1/status", nil), 403, "")
	serveIngress(t, h.server, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil), 200, `"ready"`)
}

func TestReportingWithoutLedger(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	h.server.SetLedger(nil)
	for path, status := range map[string]int{"/sdk/v1/impressions": 503, "/sdk/v1/viewability": 400} {
		serveIngress(t, h.server, httptest.NewRequestWithContext(t.Context(), http.MethodPost, path, strings.NewReader("{}")), status, "rejected")
	}
	serveIngress(t, h.server, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/click/v1/invalid", nil), 404, "not_found")
}
