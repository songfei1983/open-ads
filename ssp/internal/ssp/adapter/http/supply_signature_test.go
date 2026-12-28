package http_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
)

const signedSupplyBody = `{"id":"rtb-signed-1","imp":[{"id":"1","tagid":"` + testPlacement + `","banner":{"w":728,"h":90}}],"site":{"domain":"publisher.test"},"tmax":120}`

func signedSupplyRequest(t *testing.T, h *harness, body string) *http.Request {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, h.ts.URL+"/openrtb2/auction", strings.NewReader(body))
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

	unsigned := testRequest(t, http.MethodPost, h.ts.URL+"/openrtb2/auction", strings.NewReader(signedSupplyBody))
	unsigned.Header.Set("Content-Type", "application/json")
	unsigned.Header.Set("X-Supply-Key", supplySecret)
	checkSupplySignature(t, unsigned, http.StatusUnauthorized, "signature_required")

	signed := signedSupplyRequest(t, h, signedSupplyBody)
	checkSupplySignature(t, signed, http.StatusOK, "")

	replay := testRequest(t, http.MethodPost, h.ts.URL+"/openrtb2/auction", strings.NewReader(signedSupplyBody))
	replay.Header = signed.Header.Clone()
	checkSupplySignature(t, replay, http.StatusUnauthorized, "signature_replayed")

	tampered := signedSupplyRequest(t, h, signedSupplyBody)
	tamperedBody := strings.Replace(signedSupplyBody, `"tmax":120`, `"tmax":121`, 1)
	tampered.Body = io.NopCloser(strings.NewReader(tamperedBody))
	checkSupplySignature(t, tampered, http.StatusUnauthorized, "invalid_signature")
}
func checkSupplySignature(t *testing.T, req *http.Request, status int, code string) {
	t.Helper()
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, response.Body)
	body := readTestBody(t, response.Body)
	if response.StatusCode != status || !strings.Contains(string(body), code) {
		t.Fatalf("expected status %d and %q, got %d %s", status, code, response.StatusCode, body)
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
	defer closeTestResource(t, response.Body)
	payload := readTestBody(t, response.Body)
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
	body := readTestBody(t, response.Body)
	if err := response.Body.Close(); err != nil {
		t.Error(err)
	}
	if response.StatusCode != http.StatusForbidden || !strings.Contains(string(body), "source_ip_not_allowed") {
		t.Fatalf("blocked source: %d %s", response.StatusCode, body)
	}
	h.cfg.SupplyAllowedCIDRs = []*net.IPNet{allowed}
	response, err = http.DefaultClient.Do(signedSupplyRequest(t, h, signedSupplyBody))
	if err != nil {
		t.Fatal(err)
	}
	if err := response.Body.Close(); err != nil {
		t.Error(err)
	}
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
	body := readTestBody(t, response.Body)
	if err := response.Body.Close(); err != nil {
		t.Error(err)
	}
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
