package http_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	adapterHTTP "github.com/songfei1983/open-ads/ssp/internal/ssp/adapter/http"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/dmp"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
)

const (
	testTenant    = "018f7a3b2c9d7e1fa3b4c5d6e7f89001"
	testPublisher = "018f7a3b2c9d7e1fa3b4c5d6e7f89002"
	testProperty  = "018f7a3b2c9d7e1fa3b4c5d6e7f89003"
	testPolicy    = "018f7a3b2c9d7e1fa3b4c5d6e7f89004"
	testPlacement = "018f7a3b2c9d7e1fa3b4c5d6e7f89005"
	testSupply    = "018f7a3b2c9d7e1fa3b4c5d6e7f89006"
	testDSP       = "018f7a3b2c9d7e1fa3b4c5d6e7f89007"
	testCreative  = "018f7a3b2c9d7e1fa3b4c5d6e7f89008"
	supplySecret  = "supply-secret-value-0123456789"
)

type harness struct {
	notices  chan string
	server   *adapterHTTP.Server
	ts       *httptest.Server
	dsp      *httptest.Server
	dmpCalls *atomic.Int32
	bidCalls *atomic.Int32
	asset    []byte
	digest   string
	cfg      *config.Config
}

func newHarness(t *testing.T, dmpStatus int) *harness {
	return newBidHarness(t, dmpStatus, 2.5, true)
}

func newBidHarness(t *testing.T, dmpStatus int, price float64, mint bool) *harness {
	t.Helper()
	notices := make(chan string, 8)
	asset := []byte("png-bytes-for-render")
	digest := sha256Hex(asset)
	root := t.TempDir()
	dir := filepath.Join(root, testTenant, "assets", digest[0:2], digest[2:4])
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, digest), asset, 0o640); err != nil {
		t.Fatal(err)
	}

	var dmpCalls atomic.Int32
	dmpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dmpCalls.Add(1)
		if dmpStatus != http.StatusOK {
			w.WriteHeader(dmpStatus)
			return
		}
		if _, err := w.Write([]byte(`{"segments":[{"id":"seg-golf","name":"Golf"}]}`)); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(dmpServer.Close)

	creative := snapshot.Creative{ID: testCreative, AssetRef: "as:" + testTenant + ":" + digest,
		AssetSHA256: digest, Width: 728, Height: 90, MIMEType: "image/png",
		LandingURLHost: "publisher.test", LandingURL: "https://publisher.test/landing",
		Status: snapshot.StatusActive, Version: 1}

	var bids atomic.Int32
	dsp := startBidServer(t, creative, price, notices, &bids)
	activateTestManifest(t, dsp.URL, creative)
	h := startTestSSP(t, root, mint, dsp, dmpServer, &dmpCalls, notices, asset, digest)
	h.bidCalls = &bids
	return h
}
func startBidServer(t *testing.T, creative snapshot.Creative, price float64, notices chan<- string, bids *atomic.Int32) *httptest.Server {
	t.Helper()
	dsp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/openrtb2/bid":
			bids.Add(1)
			var request struct {
				ID string `json:"id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				return
			}
			response := map[string]any{
				"id": request.ID, "cur": "USD",
				"seatbid": []any{map[string]any{"bid": []any{map[string]any{
					"id": "bid-1", "impid": "1", "price": price, "crid": testCreative, "cid": "campaign-1", "w": 728, "h": 90,
					"nurl": "http://" + r.Host + "/win", "lurl": "http://" + r.Host + "/loss?reason=${AUCTION_LOSS}&ref=reservation-token", "burl": "http://" + r.Host + "/bill",
					"ext": map[string]any{"reservation_ref": "reservation-token", "openads": map[string]any{
						"asset_ref": creative.AssetRef, "asset_sha256": creative.AssetSHA256,
						"asset_width_px": 728, "asset_height_px": 90, "landing_url": creative.LandingURL,
					}},
				}}}},
			}
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(response); err != nil {
				t.Error(err)
			}
		default:
			if r.Header.Get("X-Notice-ID") != "" {
				notices <- r.RequestURI
			}
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(dsp.Close)

	return dsp
}
func activateTestManifest(t *testing.T, dspURL string, creative snapshot.Creative) {
	t.Helper()
	manifest := &snapshot.Manifest{
		Version: snapshot.FormatVersion(3),
		Publishers: map[string]snapshot.Publisher{
			testPublisher: {ID: testPublisher, Name: "Acme", Status: snapshot.StatusActive, Version: 1},
		},
		Properties: map[string]snapshot.Property{
			testProperty: {ID: testProperty, PublisherID: testPublisher, Name: "Site", Type: "site", ExternalID: "publisher.test", Status: snapshot.StatusActive, Version: 1},
		},
		AuctionPolicies: map[string]snapshot.AuctionPolicy{
			testPolicy: {ID: testPolicy, Name: "First price", At: 1, TieBreaker: snapshot.TieBreakerPriorityThenHash,
				FloorEnforcement: snapshot.FloorEnforcementStrict, CurrencyPolicy: snapshot.CurrencyPolicyExactMatch, Status: snapshot.StatusActive, Version: 1},
		},
		Placements: map[string]snapshot.Placement{
			testPlacement: {ID: testPlacement, PropertyID: testProperty, AuctionPolicyID: testPolicy, Name: "Leaderboard",
				MediaType: "banner", Width: 728, Height: 90, FloorCPMMicros: 1_000_000, Currency: "USD",
				PrivacyPolicy: "consent_required", AllowedOrigins: []string{"https://publisher.test"}, Status: snapshot.StatusActive, Version: 1},
		},
		SupplyEndpoints: map[string]snapshot.SupplyEndpoint{
			testSupply: {ID: testSupply, PropertyID: testProperty, Name: "Supply", ProtocolVersion: "openrtb2.6",
				CredentialSHA256: snapshot.HashSHA256Hex(supplySecret), AllowedOrigins: []string{"https://publisher.test"},
				RateLimitPerSecond: 100, Status: snapshot.StatusActive, Version: 1},
		},
		DSPEndpoints: map[string]snapshot.DSPEndpoint{
			testDSP: {ID: testDSP, Name: "DSP", BidURL: dspURL + "/openrtb2/bid", OpenRTBProfile: "openrtb2.6",
				CallbackHosts: []string{"127.0.0.1"}, Priority: 1, TimeoutMS: 100, Status: snapshot.StatusActive, Version: 1,
				CreativeWhitelist: map[string]snapshot.Creative{testCreative: creative}},
		},
	}
	if err := snapshot.Activate(manifest); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(snapshot.Reset)

}
func startTestSSP(t *testing.T, root string, mint bool, dsp, dmpServer *httptest.Server, dmpCalls *atomic.Int32, notices chan string, asset []byte, digest string) *harness {
	t.Helper()
	cfg := &config.Config{
		ServiceName: "test-ssp", Port: 8080, AdminTenantID: testTenant,
		AuctionTimeout: 150 * time.Millisecond, DMPTimeout: 50 * time.Millisecond, DSPTimeout: 50 * time.Millisecond,
		RenderTokenTTL: time.Minute, EventTokenTTL: time.Hour, MaxSegments: 10, DMPNamespace: "publisher-account-v1",
		AllowPrivateCallbacks: true,
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := adapterHTTP.NewServer(cfg, logger)
	codec, err := token.NewCodec([]byte(strings.Repeat("k", 32)), 1)
	if err != nil {
		t.Fatal(err)
	}
	if mint {
		srv.SetTokenCodec(codec)
	}
	store, err := render.NewReadStore(root)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetRenderer(&render.Renderer{Codec: codec, Store: store, TenantID: testTenant})
	srv.SetDMPAdapter(&dmp.Adapter{BaseURL: dmpServer.URL, TenantID: testTenant, Namespace: "publisher-account-v1",
		HMACKey: []byte(strings.Repeat("h", 32)), Timeout: 50 * time.Millisecond, Client: &http.Client{Timeout: time.Second}})
	srv.SetReady(true)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return &harness{notices: notices, server: srv, ts: ts, dsp: dsp, dmpCalls: dmpCalls, asset: asset, digest: digest, cfg: cfg}
}

func sha256Hex(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func TestSDKFilledRendersSSPHostedCreative(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	body := `{"request_id":"018f7a3b2c9d7e1fa3b4c5d6e7f89009","placement_id":"` + testPlacement +
		`","slot":{"id":"leaderboard","width":728,"height":90},"page":{"origin":"https://publisher.test","path":"/demo"},"consent":{"source":"test-fixture","value":"publisher-pseudonym"}}`
	request := testRequest(t, http.MethodPost, h.ts.URL+"/sdk/v1/ad-requests", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "https://publisher.test")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, response.Body)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", response.StatusCode)
	}
	if response.Header.Get("Access-Control-Allow-Origin") != "https://publisher.test" {
		t.Fatalf("missing exact CORS origin: %v", response.Header)
	}
	var ad struct {
		Status string `json:"status"`
		Ad     struct {
			CreativeID string `json:"creative_id"`
			RenderURL  string `json:"render_url"`
			ClickURL   string `json:"click_url"`
			EventToken string `json:"event_token"`
		} `json:"ad"`
		Diagnostics map[string]any `json:"diagnostics"`
	}
	if err := json.NewDecoder(response.Body).Decode(&ad); err != nil {
		t.Fatal(err)
	}
	if ad.Status != "filled" || ad.Ad.CreativeID != testCreative {
		t.Fatalf("unexpected ad response: %+v", ad)
	}
	if !strings.HasPrefix(ad.Ad.RenderURL, h.ts.URL+"/render/v1/") || !strings.HasPrefix(ad.Ad.ClickURL, h.ts.URL+"/click/v1/") {
		t.Fatalf("render/click URLs must be SSP origin: %s %s", ad.Ad.RenderURL, ad.Ad.ClickURL)
	}
	if h.dmpCalls.Load() != 1 {
		t.Fatalf("expected one DMP lookup, got %d", h.dmpCalls.Load())
	}
	checkRenderedAsset(t, h, ad.Ad.RenderURL)
}
func checkRenderedAsset(t *testing.T, h *harness, renderURL string) {
	t.Helper()
	shellResponse, err := testGet(t, renderURL)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, shellResponse.Body)
	shellBytes := readTestBody(t, shellResponse.Body)
	shell := string(shellBytes)
	if shellResponse.StatusCode != http.StatusOK || !strings.Contains(shellResponse.Header.Get("Content-Security-Policy"), "frame-ancestors https://publisher.test") {
		t.Fatalf("unexpected shell: %d %v", shellResponse.StatusCode, shellResponse.Header)
	}
	const marker = "/render/v1/assets/"
	index := strings.Index(shell, marker)
	if index < 0 {
		t.Fatalf("shell has no asset URL: %s", shell)
	}
	assetPath := shell[index:]
	if end := strings.IndexByte(assetPath, '"'); end >= 0 {
		assetPath = assetPath[:end]
	}
	assetResponse, err := testGet(t, h.ts.URL+assetPath)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, assetResponse.Body)
	assetBytes := readTestBody(t, assetResponse.Body)
	if assetResponse.StatusCode != http.StatusOK || string(assetBytes) != string(h.asset) {
		t.Fatalf("unexpected asset: %d %q", assetResponse.StatusCode, assetBytes)
	}
	if assetResponse.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("render bytes must not be cached")
	}
}

func TestSDKFailsClosedWhenDMPUnavailable(t *testing.T) {
	h := newHarness(t, http.StatusServiceUnavailable)
	body := `{"placement_id":"` + testPlacement + `","slot":{"width":728,"height":90},"page":{"origin":"https://publisher.test","path":"/demo"},"consent":{"value":"publisher-pseudonym"}}`
	request := testRequest(t, http.MethodPost, h.ts.URL+"/sdk/v1/ad-requests", strings.NewReader(body))
	request.Header.Set("Origin", "https://publisher.test")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, response.Body)
	var result struct {
		Status string `json:"status"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || result.Status != "no_fill" {
		t.Fatalf("expected fail-closed no_fill, got %d %+v", response.StatusCode, result)
	}
}

func TestSDKRejectsUnknownOriginBeforeAuction(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	body := `{"placement_id":"` + testPlacement + `","slot":{"width":728,"height":90},"page":{"origin":"https://publisher.test","path":"/demo"}}`
	request := testRequest(t, http.MethodPost, h.ts.URL+"/sdk/v1/ad-requests", strings.NewReader(body))
	request.Header.Set("Origin", "https://evil.test")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, response.Body)
	if response.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", response.StatusCode)
	}
	if h.dmpCalls.Load() != 0 {
		t.Fatal("origin rejection must not trigger downstream calls")
	}
}

func TestSupplyIngressAuthenticatesAndAuctions(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	body := `{"id":"rtb-request-1","imp":[{"id":"1","tagid":"` + testPlacement + `","banner":{"w":728,"h":90}}],"site":{"domain":"publisher.test","page":"https://publisher.test/demo"},"tmax":120,"cur":["USD"]}`
	request := testRequest(t, http.MethodPost, h.ts.URL+"/openrtb2/auction", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Supply-Key", supplySecret)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, response.Body)
	var bidResponse struct {
		ID      string `json:"id"`
		SeatBid []struct {
			Bid []struct {
				Price float64 `json:"price"`
				CRID  string  `json:"crid"`
				ADM   string  `json:"adm"`
			} `json:"bid"`
		} `json:"seatbid"`
	}
	if err := json.NewDecoder(response.Body).Decode(&bidResponse); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || bidResponse.ID != "rtb-request-1" || len(bidResponse.SeatBid) != 1 {
		t.Fatalf("unexpected supply response: %d %+v", response.StatusCode, bidResponse)
	}
	bid := bidResponse.SeatBid[0].Bid[0]
	if bid.Price != 2.5 || bid.CRID != testCreative || !strings.Contains(bid.ADM, "/render/v1/") {
		t.Fatalf("unexpected bid: %+v", bid)
	}

	unauthorized := testRequest(t, http.MethodPost, h.ts.URL+"/openrtb2/auction", strings.NewReader(body))
	unauthorized.Header.Set("X-Supply-Key", "wrong-secret-value-0123456789")
	unauthorizedResponse, err := http.DefaultClient.Do(unauthorized)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, unauthorizedResponse.Body)
	if unauthorizedResponse.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", unauthorizedResponse.StatusCode)
	}

	mismatchBody := `{"id":"rtb-2","imp":[{"id":"1","tagid":"` + testPlacement + `","banner":{"w":728,"h":90}}],"site":{"domain":"evil.test"}}`
	mismatch := testRequest(t, http.MethodPost, h.ts.URL+"/openrtb2/auction", strings.NewReader(mismatchBody))
	mismatch.Header.Set("X-Supply-Key", supplySecret)
	mismatchResponse, err := http.DefaultClient.Do(mismatch)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, mismatchResponse.Body)
	if mismatchResponse.StatusCode != http.StatusForbidden {
		t.Fatalf("expected supply mismatch 403, got %d", mismatchResponse.StatusCode)
	}
}

func TestProbesAndMissingConfiguration(t *testing.T) {
	snapshot.Reset()
	cfg := &config.Config{ServiceName: "test-ssp", Port: 8080, AuctionTimeout: 80 * time.Millisecond,
		RenderTokenTTL: time.Minute, EventTokenTTL: time.Hour, MaxSegments: 10, AdminTenantID: testTenant,
		AllowPrivateCallbacks: true}
	srv := adapterHTTP.NewServer(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	health, err := testGet(t, ts.URL+"/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, health.Body)
	if health.StatusCode != http.StatusOK {
		t.Fatalf("expected healthz 200, got %d", health.StatusCode)
	}
	ready, err := testGet(t, ts.URL+"/readyz")
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, ready.Body)
	if ready.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected not-ready without a manifest, got %d", ready.StatusCode)
	}
	request := testRequest(t, http.MethodPost, ts.URL+"/sdk/v1/ad-requests", strings.NewReader(`{"placement_id":"x","slot":{"width":1,"height":1}}`))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, response.Body)
	if response.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 without configuration, got %d", response.StatusCode)
	}
}

func TestAuctionOutcomeNotice(t *testing.T) {
	for _, input := range []struct{ path, body string }{
		{"/sdk/v1/ad-requests", `{"placement_id":"` + testPlacement + `","slot":{"id":"banner","width":728,"height":90}}`},
		{"/openrtb2/auction", `{"id":"auction","imp":[{"id":"1","tagid":"` + testPlacement + `","banner":{"w":728,"h":90}}],"site":{"domain":"publisher.test"},"tmax":120}`},
	} {
		for _, tc := range []struct {
			name  string
			price float64
			mint  bool
			want  string
		}{
			{"below_floor", 0.5, true, "/loss?reason=100&ref=reservation-token"},
			{"mint_failure", 2.5, false, "/loss?reason=101&ref=reservation-token"},
			{"filled", 2.5, true, "/win"},
		} {
			t.Run(strings.TrimPrefix(input.path, "/")+"/"+tc.name, func(t *testing.T) {
				h := newBidHarness(t, http.StatusOK, tc.price, tc.mint)
				req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, h.ts.URL+input.path, strings.NewReader(input.body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("X-Supply-Key", supplySecret)
				req.Header.Set("Origin", "https://publisher.test")
				req.Header.Set("Content-Type", "application/json")
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer closeTestResource(t, resp.Body)
				checkBidOutcome(t, resp, input.path, tc.want == "/win")
				select {
				case got := <-h.notices:
					if got != tc.want {
						t.Fatalf("got %s want %s", got, tc.want)
					}
				case <-time.After(time.Second):
					t.Fatal("missing " + tc.want)
				}
			})
		}
	}
}

func checkBidOutcome(t *testing.T, resp *http.Response, path string, filled bool) {
	t.Helper()
	var body struct {
		Status  string
		Nbr     int
		SeatBid []json.RawMessage
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	ok := body.Status == "filled" && filled || body.Status == "no_fill" && !filled
	if path == "/openrtb2/auction" {
		ok = len(body.SeatBid) == 1 && filled || body.Nbr == 2 && !filled
	}
	if resp.StatusCode != 200 || !ok {
		t.Fatalf("unexpected response %d %+v", resp.StatusCode, body)
	}
}

func testRequest(t *testing.T, method, url string, body io.Reader) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	return req
}

func testGet(t *testing.T, url string) (*http.Response, error) {
	t.Helper()
	return http.DefaultClient.Do(testRequest(t, http.MethodGet, url, nil))
}

func readTestBody(t *testing.T, body io.Reader) []byte {
	t.Helper()
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func closeTestResource(t *testing.T, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Error(err)
	}
}
