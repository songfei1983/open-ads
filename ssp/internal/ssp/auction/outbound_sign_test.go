package auction_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/auction"
)

func TestOutboundBidRequestIsSigned(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	var calls, valid atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if _, err := requestauth.Verify(r, body, secret, time.Now(), time.Minute); err == nil {
			valid.Add(1)
		}
		t.Logf("headers: ts=%q nonce=%q sig=%q", r.Header.Get("X-OpenAds-Timestamp"), r.Header.Get("X-OpenAds-Nonce"), r.Header.Get("X-OpenAds-Signature"))
		if _, err := io.WriteString(w, `{"id":"auction-1","nbr":2}`); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)

	e := engine()
	e.BidSigningSecret = secret
	manifest := manifestFor(endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, server.URL))
	outcome := e.Run(context.Background(), manifest, request())
	if outcome.Filled {
		t.Fatal("no-bid response must not fill")
	}
	if calls.Load() != 1 || valid.Load() != 1 {
		t.Fatalf("calls=%d valid signatures=%d, want 1/1", calls.Load(), valid.Load())
	}
}

func TestOutboundNoticesAreSignedOnEachAttempt(t *testing.T) {
	secret := []byte("abcdef0123456789abcdef0123456789")
	var calls atomic.Int32
	seen := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if _, err := requestauth.Verify(r, nil, secret, time.Now(), time.Minute); err != nil {
			t.Errorf("call %d signature invalid: %v", n, err)
		}
		seen <- r.Header.Get(requestauth.HeaderNonce)
		if n == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(server.Close)

	e := engine()
	e.NoticeSigningSecret = secret
	e.Notify(context.Background(), auction.Outcome{Notices: []auction.Notice{{
		URL: server.URL + "/win?price=${AUCTION_PRICE}", ReplaySafe: true,
		PriceMicros: 1_500_000, NoticeID: "notice-signature-test",
	}}})
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2 (retry after 5xx)", calls.Load())
	}
	close(seen)
	nonces := map[string]bool{}
	for nonce := range seen {
		nonces[nonce] = true
	}
	if len(nonces) != 2 {
		t.Fatalf("retry reused a nonce: %v", nonces)
	}
}

func TestPerEndpointSigningSecretOverridesGlobalForBid(t *testing.T) {
	endpointSecret := []byte("endpoint-bid-secret-0123456789abcdef")
	globalSecret := []byte("global-bid-secret-0123456789abcdef!!")
	var calls, valid atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		if _, err := requestauth.Verify(r, body, endpointSecret, time.Now(), time.Minute); err == nil {
			valid.Add(1)
		}
		if _, err := io.WriteString(w, `{"id":"auction-1","nbr":2}`); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)

	ep := endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, server.URL)
	ep.SigningSecret = string(endpointSecret)
	e := engine()
	e.BidSigningSecret = globalSecret
	outcome := e.Run(context.Background(), manifestFor(ep), request())
	if outcome.Filled || calls.Load() != 1 || valid.Load() != 1 {
		t.Fatalf("calls=%d valid endpoint signatures=%d filled=%v, want 1/1 and no fill", calls.Load(), valid.Load(), outcome.Filled)
	}
}

func TestPerEndpointSigningSecretSignsNotices(t *testing.T) {
	endpointSecret := []byte("endpoint-notice-secret-0123456789abcdef")
	globalSecret := []byte("global-notice-secret-0123456789abcdef!!")
	var calls, valid atomic.Int32
	noticeServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if _, err := requestauth.Verify(r, nil, endpointSecret, time.Now(), time.Minute); err == nil {
			valid.Add(1)
		} else {
			t.Errorf("notice signature did not use endpoint secret: %v", err)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(noticeServer.Close)

	high, _ := bidder(t, 2.5, func(response map[string]any) {
		seat := response["seatbid"].([]any)[0].(map[string]any)
		bid := seat["bid"].([]any)[0].(map[string]any)
		bid["nurl"] = noticeServer.URL + "/win?price=${AUCTION_PRICE}"
		bid["lurl"] = ""
		bid["burl"] = ""
	})
	ep := endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, high.URL)
	ep.SigningSecret = string(endpointSecret)
	e := engine()
	e.NoticeSigningSecret = globalSecret
	outcome := e.Run(context.Background(), manifestFor(ep), request())
	if !outcome.Filled || len(outcome.Notices) != 1 {
		t.Fatalf("expected one filled outcome with one notice: %+v", outcome)
	}
	e.Notify(context.Background(), outcome)
	if calls.Load() != 1 || valid.Load() != 1 {
		t.Fatalf("notice calls=%d valid endpoint signatures=%d, want 1/1", calls.Load(), valid.Load())
	}
}
