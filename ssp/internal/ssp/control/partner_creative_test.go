package control

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

const partnerSecret = "partner-signing-secret-0123456789abcdef"

func partnerSignedRequest(t *testing.T, method, target string, body []byte, secret string, timestamp int64, nonce string) *http.Request {
	t.Helper()
	request := httptest.NewRequestWithContext(t.Context(), method, target, bytes.NewReader(body))
	if len(body) > 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set(requestauth.HeaderTimestamp, strconv.FormatInt(timestamp, 10))
	request.Header.Set(requestauth.HeaderNonce, nonce)
	request.Header.Set(requestauth.HeaderSignature, requestauth.Sign(
		[]byte(secret), request.Method, request.Host, request.URL.RequestURI(), timestamp, nonce, body,
	))
	return request
}

func partnerTestHandler(store ManagementStore, uploader CreativeAssetUploader, endpointID string, nonceUsed map[string]bool) http.Handler {
	return NewPartnerHandler(PartnerHandlerConfig{
		Store: store, Uploader: uploader, TenantHex: strings.Repeat("a", 32),
		SignatureTTL: 5 * time.Minute,
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		LookupSecret: func(id string) (string, bool) {
			if id == endpointID {
				return partnerSecret, true
			}
			return "", false
		},
		ConsumeNonce: func(_ context.Context, _, nonce string, _ time.Time) bool {
			if nonceUsed[nonce] {
				return false
			}
			nonceUsed[nonce] = true
			return true
		},
	})
}

func TestPartnerCreativeUploadRequiresSignatureAndPreventsReplay(t *testing.T) {
	endpointID := strings.Repeat("d", 32)
	store := &fakeStore{}
	assetStore, err := render.NewReadStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	handler := partnerTestHandler(store, assetStore, endpointID, map[string]bool{})
	target := "/partner/v1/dsp-endpoints/" + endpointID + "/creative-assets"

	var imageBuffer bytes.Buffer
	if err := png.Encode(&imageBuffer, image.NewRGBA(image.Rect(0, 0, 3, 5))); err != nil {
		t.Fatal(err)
	}
	payload := imageBuffer.Bytes()
	unsigned := httptest.NewRequestWithContext(t.Context(), http.MethodPost, target, bytes.NewReader(payload))
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, unsigned)
	if recorder.Code != http.StatusUnauthorized || !strings.Contains(recorder.Body.String(), "signature_required") {
		t.Fatalf("unsigned partner upload: %d %s", recorder.Code, recorder.Body.String())
	}

	timestamp := time.Now().Unix()
	first := partnerSignedRequest(t, http.MethodPost, target, payload, partnerSecret, timestamp, "partner-nonce-upload-1")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, first)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("signed partner upload: %d %s", recorder.Code, recorder.Body.String())
	}
	var uploaded render.UploadResult
	if err := json.NewDecoder(recorder.Body).Decode(&uploaded); err != nil {
		t.Fatal(err)
	}
	if uploaded.WidthPx != 3 || uploaded.HeightPx != 5 || uploaded.MIMEType != "image/png" || uploaded.AssetSHA256 == "" {
		t.Fatalf("unexpected partner upload result: %+v", uploaded)
	}

	replay := partnerSignedRequest(t, http.MethodPost, target, payload, partnerSecret, timestamp, "partner-nonce-upload-1")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, replay)
	if recorder.Code != http.StatusUnauthorized || !strings.Contains(recorder.Body.String(), "signature_replayed") {
		t.Fatalf("replayed partner upload: %d %s", recorder.Code, recorder.Body.String())
	}

	wrong := partnerSignedRequest(t, http.MethodPost, target, payload, "wrong-secret-0123456789abcdef", timestamp, "partner-nonce-upload-2")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, wrong)
	if recorder.Code != http.StatusUnauthorized || !strings.Contains(recorder.Body.String(), "invalid_signature") {
		t.Fatalf("wrongly signed partner upload: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestPartnerCreativeRegistryScopesWritesAndLists(t *testing.T) {
	endpointID := strings.Repeat("e", 32)
	store := &fakeStore{}
	handler := partnerTestHandler(store, nil, endpointID, map[string]bool{})
	uploaded := render.UploadResult{
		AssetRef:    "as:" + strings.Repeat("a", 32) + ":" + strings.Repeat("b", 64),
		AssetSHA256: strings.Repeat("b", 64), WidthPx: 3, HeightPx: 5, MIMEType: "image/png",
	}
	registration := CreativeRegistration{
		CreativeID: strings.Repeat("c", 32), AssetRef: uploaded.AssetRef, AssetSHA256: uploaded.AssetSHA256,
		Width: uploaded.WidthPx, Height: uploaded.HeightPx, MIMEType: uploaded.MIMEType,
		LandingURL: "https://advertiser.example/landing", LandingURLHost: "advertiser.example", Status: "active",
	}
	body, err := json.Marshal(CreativeRegistryUpsert{Creatives: []CreativeRegistration{registration}})
	if err != nil {
		t.Fatal(err)
	}
	registryPath := "/partner/v1/dsp-endpoints/" + endpointID + "/creative-registry"
	writeRequest := partnerSignedRequest(t, http.MethodPost, registryPath, body, partnerSecret, time.Now().Unix(), "partner-nonce-registry-1")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, writeRequest)
	if recorder.Code != http.StatusOK {
		t.Fatalf("partner registry write: %d %s", recorder.Code, recorder.Body.String())
	}
	var result CreativeRegistryResult
	if err := json.NewDecoder(recorder.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	if result.AcceptedCount != 1 || len(result.Rejected) != 0 {
		t.Fatalf("unexpected partner registry result: %+v", result)
	}
	if store.registryEndpoint != endpointID || len(store.registryEntries) != 1 {
		t.Fatalf("partner registry write escaped its endpoint scope: endpoint=%q entries=%d", store.registryEndpoint, len(store.registryEntries))
	}

	listRequest := partnerSignedRequest(t, http.MethodGet, registryPath, nil, partnerSecret, time.Now().Unix(), "partner-nonce-registry-2")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, listRequest)
	if recorder.Code != http.StatusOK {
		t.Fatalf("partner registry list: %d %s", recorder.Code, recorder.Body.String())
	}
	var listed CreativeWhitelistResponse
	if err := json.NewDecoder(recorder.Body).Decode(&listed); err != nil {
		t.Fatal(err)
	}
	if listed.DSPEndpointID != endpointID {
		t.Fatalf("partner registry list returned another endpoint: %q", listed.DSPEndpointID)
	}
}

func TestPartnerCreativeRejectsUnknownEndpoint(t *testing.T) {
	handler := partnerTestHandler(&fakeStore{}, nil, strings.Repeat("e", 32), map[string]bool{})
	target := "/partner/v1/dsp-endpoints/" + strings.Repeat("f", 32) + "/creative-registry"
	request := partnerSignedRequest(t, http.MethodGet, target, nil, partnerSecret, time.Now().Unix(), "partner-nonce-unknown-1")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("unknown partner endpoint: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestPartnerHandlerEnforcesEndpointSourceIPAllowlist(t *testing.T) {
	endpointID := strings.Repeat("f", 32)
	nonceUsed := map[string]bool{}
	handler := NewPartnerHandler(PartnerHandlerConfig{
		Store: &fakeStore{}, TenantHex: strings.Repeat("a", 32), SignatureTTL: 5 * time.Minute,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		LookupSecret: func(id string) (string, bool) {
			return partnerSecret, id == endpointID
		},
		LookupEndpoint: func(id string) (snapshot.DSPEndpoint, bool) {
			return snapshot.DSPEndpoint{ID: endpointID, PartnerAllowedCIDRs: []string{"10.0.0.0/8"}}, id == endpointID
		},
		ConsumeNonce: func(_ context.Context, _, nonce string, _ time.Time) bool {
			if nonceUsed[nonce] {
				return false
			}
			nonceUsed[nonce] = true
			return true
		},
	})
	target := "/partner/v1/dsp-endpoints/" + endpointID + "/creative-registry"
	allowed := partnerSignedRequest(t, http.MethodGet, target, nil, partnerSecret, time.Now().Unix(), "partner-guard-ip-1")
	allowed.RemoteAddr = "10.8.9.10:4567"
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, allowed)
	if recorder.Code != http.StatusOK {
		t.Fatalf("allowlisted partner source IP: %d %s", recorder.Code, recorder.Body.String())
	}
	denied := partnerSignedRequest(t, http.MethodGet, target, nil, partnerSecret, time.Now().Unix(), "partner-guard-ip-2")
	denied.RemoteAddr = "192.0.2.99:4567"
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, denied)
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "source_ip_not_allowed") {
		t.Fatalf("non-allowlisted partner source IP: %d %s", recorder.Code, recorder.Body.String())
	}
}

type partnerTestLimiter struct {
	remaining int
	keys      []string
	rates     []int
}

func (l *partnerTestLimiter) AllowContext(_ context.Context, key string, rate int) bool {
	l.keys = append(l.keys, key)
	l.rates = append(l.rates, rate)
	if l.remaining <= 0 {
		return false
	}
	l.remaining--
	return true
}

func TestPartnerHandlerEnforcesEndpointQPSLimit(t *testing.T) {
	endpointID := strings.Repeat("f", 32)
	limiter := &partnerTestLimiter{remaining: 1}
	handler := NewPartnerHandler(PartnerHandlerConfig{
		Store: &fakeStore{}, TenantHex: strings.Repeat("a", 32), SignatureTTL: 5 * time.Minute,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		LookupSecret: func(id string) (string, bool) {
			return partnerSecret, id == endpointID
		},
		LookupEndpoint: func(id string) (snapshot.DSPEndpoint, bool) {
			return snapshot.DSPEndpoint{ID: endpointID, PartnerQPSLimit: 3}, id == endpointID
		},
		Limiter:      limiter,
		ConsumeNonce: func(context.Context, string, string, time.Time) bool { return true },
	})
	target := "/partner/v1/dsp-endpoints/" + endpointID + "/creative-registry"
	first := partnerSignedRequest(t, http.MethodGet, target, nil, partnerSecret, time.Now().Unix(), "partner-guard-qps-1")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, first)
	if recorder.Code != http.StatusOK {
		t.Fatalf("partner request within QPS quota: %d %s", recorder.Code, recorder.Body.String())
	}
	second := partnerSignedRequest(t, http.MethodGet, target, nil, partnerSecret, time.Now().Unix(), "partner-guard-qps-2")
	recorder = httptest.NewRecorder()
	handler.ServeHTTP(recorder, second)
	if recorder.Code != http.StatusTooManyRequests || recorder.Header().Get("Retry-After") != "1" ||
		!strings.Contains(recorder.Body.String(), "partner_rate_limited") {
		t.Fatalf("partner request above QPS quota: %d %s", recorder.Code, recorder.Body.String())
	}
	if len(limiter.keys) != 2 || limiter.keys[0] != "partner-api:"+endpointID || limiter.rates[0] != 3 {
		t.Fatalf("partner limiter calls = keys %v rates %v", limiter.keys, limiter.rates)
	}
}
