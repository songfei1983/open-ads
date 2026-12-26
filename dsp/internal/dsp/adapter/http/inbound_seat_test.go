package http_test

import (
	"context"
	"encoding/json"

	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	adapterHTTP "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/identity/requestauth"
)

const (
	seatSecretA = "seat-a-secret-0123456789abcdefghijklmnopqrstuvwxyz"
	seatSecretB = "seat-b-secret-zyxwvutsrqponmlkjihgfedcba9876543210"
)

type seatBidDecisioner struct{}

func (seatBidDecisioner) Decide(_ context.Context, req decision.Request) (decision.Response, error) {
	return decision.Response{
		RequestID: req.ID, Candidate: true, BidID: "seat-bid-1",
		Price: 1.25, Currency: "USD", AdMarkup: "<div>seat bid</div>",
		CreativeID: "creative-1", CampaignID: "campaign-1",
		Width: 300, Height: 250,
	}, nil
}

func newSeatTestServer(t *testing.T, seats []config.InboundSeat) *httptest.Server {
	t.Helper()
	cfg := &config.Config{
		ServiceName: "test-dsp", Port: 8081, BidTimeout: 50 * time.Millisecond,
		InboundSeats: seats, InboundSignatureTTL: time.Minute,
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := adapterHTTP.NewServer(cfg, logger)
	srv.SetReady(true)
	srv.SetDecisioner(seatBidDecisioner{})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return ts
}

func signedSeatBidRequest(t *testing.T, endpoint, seatID, secret, body string, signedAt time.Time) *http.Request {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint+"/openrtb2/bid", strings.NewReader(body))
	if err != nil {
		t.Fatalf("create request: %v", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(requestauth.HeaderSeatID, seatID)
	if err := requestauth.SignRequest(request, []byte(body), []byte(secret), signedAt); err != nil {
		t.Fatalf("sign request: %v", err)
	}
	return request
}

func responseCode(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer closeTestResource(t, resp.Body)
	var payload struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode response error: %v", err)
	}
	return payload.Code
}

func TestBidSeatHeaderIsRequiredWhenSeatsConfigured(t *testing.T) {
	ts := newSeatTestServer(t, []config.InboundSeat{{SeatID: "seat-a", APIKey: seatSecretA}})
	body := `{"id":"seat-req-1","imp":[{"id":"1"}]}`

	unsigned := newTestRequest(t, http.MethodPost, ts.URL+"/openrtb2/bid", strings.NewReader(body))
	unsigned.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(unsigned)
	if err != nil {
		t.Fatalf("missing seat request: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized || responseCode(t, resp) != "seat_required" {
		t.Fatalf("missing seat should return 401 seat_required, got %d", resp.StatusCode)
	}

	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/openrtb2/bid", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set(requestauth.HeaderSeatID, "seat-unknown")
	resp, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("unknown seat request: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized || responseCode(t, resp) != "unknown_seat" {
		t.Fatalf("unknown seat should return 401 unknown_seat, got %d", resp.StatusCode)
	}
}

func TestBidSeatSignatureReplayAndSeatIsolation(t *testing.T) {
	ts := newSeatTestServer(t, []config.InboundSeat{
		{SeatID: "seat-a", APIKey: seatSecretA},
		{SeatID: "seat-b", APIKey: seatSecretB},
	})
	body := `{"id":"seat-req-2","imp":[{"id":"1"}]}`
	signedAt := time.Now()

	request := signedSeatBidRequest(t, ts.URL, "seat-a", seatSecretA, body, signedAt)
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("signed seat request: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("valid seat signature should return 200, got %d: %s", resp.StatusCode, readBody(t, resp))
	}
	checkSeatBid(t, resp)
	// Replaying the same signed request must be refused.
	replayHeaders := request.Header.Clone()
	replay, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/openrtb2/bid", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	replay.Header = replayHeaders
	resp, err = http.DefaultClient.Do(replay)
	if err != nil {
		t.Fatalf("replay request: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized || responseCode(t, resp) != "signature_replayed" {
		t.Fatalf("replayed nonce should return 401 signature_replayed, got %d", resp.StatusCode)
	}

	// A seat signature cannot be reused for another seat.
	request = signedSeatBidRequest(t, ts.URL, "seat-b", seatSecretA, body, time.Now())
	resp, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("wrong seat secret request: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized || responseCode(t, resp) != "invalid_signature" {
		t.Fatalf("seat-b signed with seat-a key should return 401 invalid_signature, got %d", resp.StatusCode)
	}

	// A valid seat-b signature is accepted and echoes seat-b.
	request = signedSeatBidRequest(t, ts.URL, "seat-b", seatSecretB, body, time.Now())
	resp, err = http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("seat-b request: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("seat-b valid signature should return 200, got %d: %s", resp.StatusCode, readBody(t, resp))
	}
	closeTestResource(t, resp.Body)
}

func TestBidSeatRejectsTamperedBodyAndStaleTimestamp(t *testing.T) {
	ts := newSeatTestServer(t, []config.InboundSeat{{SeatID: "seat-a", APIKey: seatSecretA}})
	body := `{"id":"seat-req-3","imp":[{"id":"1"}]}`
	signed := signedSeatBidRequest(t, ts.URL, "seat-a", seatSecretA, body, time.Now())

	tampered, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/openrtb2/bid", strings.NewReader(`{"id":"tampered","imp":[{"id":"1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	tampered.Header = signed.Header.Clone()
	resp, err := http.DefaultClient.Do(tampered)
	if err != nil {
		t.Fatalf("tampered request: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized || responseCode(t, resp) != "invalid_signature" {
		t.Fatalf("tampered body should return 401 invalid_signature, got %d", resp.StatusCode)
	}

	stale := signedSeatBidRequest(t, ts.URL, "seat-a", seatSecretA, body, time.Now().Add(-2*time.Minute))
	resp, err = http.DefaultClient.Do(stale)
	if err != nil {
		t.Fatalf("stale request: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized || responseCode(t, resp) != "signature_expired" {
		t.Fatalf("stale timestamp should return 401 signature_expired, got %d", resp.StatusCode)
	}

	unsigned, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/openrtb2/bid", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	unsigned.Header.Set("Content-Type", "application/json")
	unsigned.Header.Set(requestauth.HeaderSeatID, "seat-a")
	resp, err = http.DefaultClient.Do(unsigned)
	if err != nil {
		t.Fatalf("unsigned request: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized || responseCode(t, resp) != "signature_required" {
		t.Fatalf("unsigned request should return 401 signature_required, got %d", resp.StatusCode)
	}
}

func TestBidSeatSourceCIDR(t *testing.T) {
	_, loopback, err := net.ParseCIDR("127.0.0.0/8")
	if err != nil {
		t.Fatal(err)
	}
	ts := newSeatTestServer(t, []config.InboundSeat{{
		SeatID: "seat-a", APIKey: seatSecretA, AllowedCIDRs: []string{"127.0.0.0/8"}, AllowedNets: []*net.IPNet{loopback},
	}})
	body := `{"id":"seat-req-4","imp":[{"id":"1"}]}`
	resp, err := http.DefaultClient.Do(signedSeatBidRequest(t, ts.URL, "seat-a", seatSecretA, body, time.Now()))
	if err != nil {
		t.Fatalf("allowed source request: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("allowed source should return 200, got %d: %s", resp.StatusCode, readBody(t, resp))
	}
	closeTestResource(t, resp.Body)

	_, denied, err := net.ParseCIDR("203.0.113.0/24")
	if err != nil {
		t.Fatal(err)
	}
	deniedServer := newSeatTestServer(t, []config.InboundSeat{{
		SeatID: "seat-a", APIKey: seatSecretA, AllowedCIDRs: []string{"203.0.113.0/24"}, AllowedNets: []*net.IPNet{denied},
	}})
	resp, err = http.DefaultClient.Do(signedSeatBidRequest(t, deniedServer.URL, "seat-a", seatSecretA, body, time.Now()))
	if err != nil {
		t.Fatalf("denied source request: %v", err)
	}
	if resp.StatusCode != http.StatusForbidden || responseCode(t, resp) != "source_ip_not_allowed" {
		t.Fatalf("disallowed source should return 403 source_ip_not_allowed, got %d", resp.StatusCode)
	}
}

func readBody(t *testing.T, resp *http.Response) string {
	defer closeTestResource(t, resp.Body)
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2048))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func checkSeatBid(t *testing.T, resp *http.Response) {
	t.Helper()
	defer closeTestResource(t, resp.Body)
	var payload struct {
		SeatBid []struct {
			Seat string `json:"seat"`
		} `json:"seatbid"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatalf("decode bid response: %v", err)
	}

	if len(payload.SeatBid) != 1 || payload.SeatBid[0].Seat != "seat-a" {
		t.Fatalf("authenticated seat must be echoed in seatbid, got %+v", payload.SeatBid)
	}
}
