//go:build nonceprobe

package http

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/valkey"
)

var probeOldKey, probeNewKey = []byte("synthetic-old"), []byte("synthetic-new")

const probeSeat = "seat-a"
const probePurpose = "bid"
const probeSkew = time.Second

type probeFixture struct {
	a, b   probeStore
	client func() *valkey.Client
	now    time.Time
	signed func() string
	admit  func(NonceStore, string, string, time.Time, []byte, ...[]byte) bool
}

func newProbeFixture(t *testing.T) probeFixture {
	addr := os.Getenv("NONCE_PROBE_ADDR")
	if host, _, err := net.SplitHostPort(addr); err != nil || host != "127.0.0.1" {
		t.Fatal("isolated loopback Valkey required")
	}
	client := func() *valkey.Client { return &valkey.Client{Address: addr, Timeout: 300 * time.Millisecond} }
	a, b := probeStore{client()}, probeStore{client()}
	now := time.Now().Truncate(time.Second)
	// Each subtest gets a fresh v1 request. A trusted route binds seat-a.
	signed := func() string {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "https://example.test/bid", nil)
		if err := requestauth.SignRequest(r, nil, probeOldKey, now.Add(probeSkew)); err != nil {
			t.Fatal(err)
		}
		return r.Header.Get(requestauth.HeaderNonce)
	}
	admit := func(store NonceStore, nonce, claimed string, at time.Time, key []byte, allowed ...[]byte) bool {
		r := httptest.NewRequestWithContext(t.Context(), "POST", "https://example.test/bid", nil)
		r.Header.Set(requestauth.HeaderSeatID, claimed)
		r.Header.Set(requestauth.HeaderNonce, nonce)
		ts := now.Add(probeSkew).Unix()
		r.Header.Set(requestauth.HeaderTimestamp, strconv.FormatInt(ts, 10))
		r.Header.Set(requestauth.HeaderSignature, requestauth.Sign(key, r.Method, r.Host, r.URL.RequestURI(), ts, nonce, nil))
		if r.Header.Get(requestauth.HeaderSeatID) != probeSeat {
			return false
		}
		for _, secret := range allowed {
			if n, err := requestauth.Verify(r, nil, secret, at, probeSkew); err == nil {
				ok, err := store.CheckAndClaim(t.Context(), probePurpose, probeSeat, n, probeSkew)
				return err == nil && ok
			}
		}
		return false
	}
	return probeFixture{a, b, client, now, signed, admit}
}
func TestNonceProbeReplicas(t *testing.T) {
	f := newProbeFixture(t)
	n := f.signed()
	start := make(chan struct{})
	results := make(chan bool, 32)
	for i := range cap(results) {
		go func() {
			<-start
			results <- f.admit([]probeStore{f.a, f.b}[i%2], n, probeSeat, f.now, probeOldKey, probeOldKey)
		}()
	}
	close(start)
	wins := 0
	for range cap(results) {
		if <-results {
			wins++
		}
	}
	if wins != 1 {
		t.Fatalf("accepted %d", wins)
	}
}
func TestNonceProbeScope(t *testing.T) {
	f := newProbeFixture(t)
	n := f.signed()
	if f.admit(f.a, n, "seat-b", f.now, probeOldKey, probeOldKey) || f.admit(f.a, n, probeSeat, f.now, probeNewKey, probeOldKey) || !f.admit(f.a, n, probeSeat, f.now, probeOldKey, probeOldKey) {
		t.Fatal("authorization")
	}
	for _, s := range [][2]string{{"notice", probeSeat}, {probePurpose, "seat-b"}, {"x:y", "z"}, {"x", "y:z"}} {
		if ok, err := f.b.CheckAndClaim(t.Context(), s[0], s[1], n, probeSkew); !ok || err != nil {
			t.Fatal("scope collision")
		}
	}
}
func TestNonceProbeExpiry(t *testing.T) {
	f := newProbeFixture(t)
	n := f.signed()
	if !f.admit(f.a, n, probeSeat, f.now, probeOldKey, probeOldKey) {
		t.Fatal("future boundary")
	}
	ttl, err := f.client().Do(t.Context(), "PTTL", probeKey(probePurpose, probeSeat, n))
	ms, valid := ttl.(int64)
	if err != nil || !valid || ms < 2500 || ms > 3000 {
		t.Fatalf("unexpected TTL %v", ttl)
	}
	if f.admit(f.b, n, probeSeat, f.now.Add(3*time.Second-time.Nanosecond), probeOldKey, probeOldKey) {
		t.Fatal("last valid second")
	}
	time.Sleep(3100 * time.Millisecond)
	if f.admit(f.b, n, probeSeat, f.now.Add(3*time.Second), probeOldKey, probeOldKey) {
		t.Fatal("expired signature")
	}
	if ok, err := f.b.CheckAndClaim(t.Context(), probePurpose, probeSeat, n, probeSkew); !ok || err != nil {
		t.Fatal("claim did not expire")
	}
}
func TestNonceProbeFailure(t *testing.T) {
	f := newProbeFixture(t)
	n := f.signed()
	offline := probeStore{&valkey.Client{Address: "127.0.0.1:0", Timeout: 100 * time.Millisecond}}
	if ok, err := offline.CheckAndClaim(t.Context(), probePurpose, probeSeat, n, probeSkew); ok || err == nil {
		t.Fatal("outage must return an error")
	}
	if f.admit(offline, n, probeSeat, f.now, probeOldKey, probeOldKey) || !f.admit(f.b, n, probeSeat, f.now, probeOldKey, probeOldKey) {
		t.Fatal("outage recovery")
	}
	n = f.signed()
	if ok, err := f.b.CheckAndClaim(t.Context(), probePurpose, probeSeat, n, probeSkew); !ok || err != nil {
		t.Fatal("initial claim")
	}
	if ok, err := f.a.CheckAndClaim(t.Context(), probePurpose, probeSeat, n, probeSkew); ok || err != nil {
		t.Fatal("replay must be a clean denial")
	}
	n = f.signed()
	if f.admit(probeStore{lostProbeReply{f.client()}}, n, probeSeat, f.now, probeOldKey, probeOldKey) || f.admit(f.b, n, probeSeat, f.now, probeOldKey, probeOldKey) {
		t.Fatal("uncertain claim")
	}
}
func TestNonceProbeRotation(t *testing.T) {
	f := newProbeFixture(t)
	n := f.signed()
	if !f.admit(f.a, n, probeSeat, f.now, probeOldKey, probeNewKey, probeOldKey) || f.admit(probeStore{f.client()}, n, probeSeat, f.now, probeNewKey, probeNewKey) {
		t.Fatal("rotation replay")
	}
	n = f.signed()
	if f.admit(f.a, n, probeSeat, f.now, probeOldKey, probeNewKey) || !f.admit(f.b, n, probeSeat, f.now, probeNewKey, probeNewKey) {
		t.Fatal("revocation")
	}
}

type lostProbeReply struct{ sharedValkeyClient }

func (c lostProbeReply) Do(ctx context.Context, args ...string) (any, error) {
	if _, err := c.sharedValkeyClient.Do(ctx, args...); err != nil {
		return nil, err
	}
	return nil, context.DeadlineExceeded
}

type NonceStore interface {
	CheckAndClaim(ctx context.Context, purpose, principal, nonce string, skew time.Duration) (bool, error)
}

type probeStore struct{ db sharedValkeyClient }

func probeKey(purpose, principal, nonce string) string {
	return fmt.Sprintf("probe:nonce:%x", sha256.Sum256([]byte(fmt.Sprintf("%q:%q:%q", purpose, principal, nonce))))
}

func (s probeStore) CheckAndClaim(ctx context.Context, purpose, principal, nonce string, skew time.Duration) (bool, error) {
	if purpose == "" || principal == "" || nonce == "" || skew < 0 {
		return false, fmt.Errorf("invalid claim")
	}
	ms := (2*int64(skew/time.Second) + 1) * 1000
	reply, err := s.db.Do(ctx, "SET", probeKey(purpose, principal, nonce), "1", "NX", "PX", strconv.FormatInt(ms, 10))
	if err != nil {
		return false, err
	}
	if reply == nil {
		return false, nil
	}
	if reply != "OK" {
		return false, fmt.Errorf("unexpected claim reply")
	}
	return true, nil
}
