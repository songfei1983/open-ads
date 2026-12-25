package http_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/requestauth"
)

const signedSupplyBody = `{"id":"rtb-signed-1","imp":[{"id":"1","tagid":"` + testPlacement + `","banner":{"w":728,"h":90}}],"site":{"domain":"publisher.test"},"tmax":120}`

func signedSupplyRequest(t *testing.T, h *harness, body string) *http.Request {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, h.ts.URL+"/openrtb2/auction", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Supply-Key", supplySecret)
	if err := requestauth.SignRequest(request, []byte(body), []byte(supplySecret), time.Now()); err != nil {
		t.Fatal(err)
	}
	return request
}

func TestSupplyRequestsRequireFreshSignature(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	h.cfg.RequireSupplySignature = true
	h.cfg.RequestSignatureTTL = 5 * time.Minute

	unsigned, _ := http.NewRequest(http.MethodPost, h.ts.URL+"/openrtb2/auction", strings.NewReader(signedSupplyBody))
	unsigned.Header.Set("Content-Type", "application/json")
	unsigned.Header.Set("X-Supply-Key", supplySecret)
	response, err := http.DefaultClient.Do(unsigned)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "signature_required") {
		t.Fatalf("unsigned request: %d %s", response.StatusCode, body)
	}

	signed := signedSupplyRequest(t, h, signedSupplyBody)
	response, err = http.DefaultClient.Do(signed)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("signed request: expected 200, got %d", response.StatusCode)
	}

	replay, _ := http.NewRequest(http.MethodPost, h.ts.URL+"/openrtb2/auction", strings.NewReader(signedSupplyBody))
	for key, values := range signed.Header {
		for _, value := range values {
			replay.Header.Add(key, value)
		}
	}
	response, err = http.DefaultClient.Do(replay)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "signature_replayed") {
		t.Fatalf("replayed request: %d %s", response.StatusCode, body)
	}

	tampered := signedSupplyRequest(t, h, signedSupplyBody)
	tamperedBody := strings.Replace(signedSupplyBody, `"tmax":120`, `"tmax":121`, 1)
	tampered.Body = io.NopCloser(strings.NewReader(tamperedBody))
	response, err = http.DefaultClient.Do(tampered)
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "invalid_signature") {
		t.Fatalf("tampered request: %d %s", response.StatusCode, body)
	}
}

func TestPublicBaseURLControlsMintedRenderURL(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	h.cfg.RequestSignatureTTL = 5 * time.Minute
	h.cfg.PublicBaseURL = "https://edge.ssp.example.test"
	response, err := http.DefaultClient.Do(signedSupplyRequest(t, h, signedSupplyBody))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	payload, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(payload), `https://edge.ssp.example.test/render/v1/`) {
		t.Fatalf("public origin not used: %d %s", response.StatusCode, payload)
	}
	if strings.Contains(string(payload), h.ts.URL) {
		t.Fatalf("request Host leaked into minted URLs: %s", payload)
	}
}

func TestSupplySourceIPAllowlist(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	_, blocked, err := net.ParseCIDR("192.0.2.0/24")
	if err != nil {
		t.Fatal(err)
	}
	_, allowed, err := net.ParseCIDR("127.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	h.cfg.SupplyAllowedCIDRs = []*net.IPNet{blocked}
	response, err := http.DefaultClient.Do(signedSupplyRequest(t, h, signedSupplyBody))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "source_ip_not_allowed") {
		t.Fatalf("blocked source: %d %s", response.StatusCode, body)
	}
	h.cfg.SupplyAllowedCIDRs = []*net.IPNet{allowed}
	response, err = http.DefaultClient.Do(signedSupplyRequest(t, h, signedSupplyBody))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("allowed source: expected 200, got %d", response.StatusCode)
	}
}

type sharedNonceStub struct {
	reply any
	calls [][]string
}

func (s *sharedNonceStub) Do(_ context.Context, args ...string) (any, error) {
	s.calls = append(s.calls, append([]string(nil), args...))
	return s.reply, nil
}

func TestSupplySignatureReplayUsesSharedNonceStore(t *testing.T) {
	h := newHarness(t, http.StatusOK)
	h.cfg.RequireSupplySignature = true
	h.cfg.RequestSignatureTTL = 5 * time.Minute
	stub := &sharedNonceStub{reply: nil}
	h.server.SetSharedValkey(stub)
	response, err := http.DefaultClient.Do(signedSupplyRequest(t, h, signedSupplyBody))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), "signature_replayed") {
		t.Fatalf("shared nonce rejection: %d %s", response.StatusCode, body)
	}
	found := false
	for _, call := range stub.calls {
		if len(call) > 0 && call[0] == "SET" {
			found = true
			if len(call) != 6 || call[3] != "NX" || call[4] != "PX" || call[5] != "300000" {
				t.Fatalf("unexpected shared nonce call: %#v", call)
			}
		}
	}
	if !found {
		t.Fatal("expected the supply signature check to use the shared nonce store")
	}
}
