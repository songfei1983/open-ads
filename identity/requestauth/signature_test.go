package requestauth

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSignedRetryAndTimestampWindow(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "POST", "https://ads.example.test/win?q=1", nil)
	body, key := []byte("billable"), []byte("synthetic-test-key")
	now := time.Unix(1700000000, 0)
	if err := SignRequest(r, body, nil, now); err != nil || HasAnySignature(r) {
		t.Fatalf("unsigned mode: %v", err)
	}
	last := ""
	for range 2 {
		if err := SignRequest(r, body, key, now); err != nil {
			t.Fatal(err)
		}
		nonce, err := Verify(r, body, key, now.Add(time.Minute), time.Minute)
		if err != nil || nonce == "" || nonce == last || nonce != r.Header.Get(HeaderNonce) {
			t.Fatalf("retry did not produce a fresh verified nonce: %v", err)
		}
		last = nonce
		for _, delta := range []time.Duration{-61 * time.Second, 61 * time.Second} {
			if got, err := Verify(r, body, key, now.Add(delta), time.Minute); !errors.Is(err, ErrTimestamp) || got != "" {
				t.Errorf("outside skew %v: %q %v", delta, got, err)
			}
		}
	}
}

func TestSignatureRejectsIncompleteOrChangedRequests(t *testing.T) {
	r := httptest.NewRequestWithContext(t.Context(), "POST", "https://ads.example.test/settle?currency=USD", nil)
	now := time.Unix(1700000000, 0)
	body, key := []byte("amount=4200"), []byte("synthetic-test-key")
	if err := SignRequest(r, body, key, now); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*http.Request)
		want   error
	}{
		{"partial", func(q *http.Request) { q.Header.Del(HeaderSignature) }, ErrMissingHeaders},
		{"timestamp", func(q *http.Request) { q.Header.Set(HeaderTimestamp, "bad") }, ErrMalformed},
		{"short nonce", func(q *http.Request) { q.Header.Set(HeaderNonce, "short") }, ErrMalformed},
		{"nonce syntax", func(q *http.Request) { q.Header.Set(HeaderNonce, strings.Repeat("a", 16)+"/") }, ErrMalformed},
		{"version", func(q *http.Request) { q.Header.Set(HeaderSignature, "v2=other") }, ErrMalformed},
		{"host", func(q *http.Request) { q.Host = "other.example.test" }, ErrSignature},
		{"method", func(q *http.Request) { q.Method = "GET" }, ErrSignature},
		{"query", func(q *http.Request) { q.URL.RawQuery = "currency=EUR" }, ErrSignature},
	} {
		q := r.Clone(t.Context())
		tc.change(q)
		nonce, err := Verify(q, body, key, now, time.Minute)
		if !HasAnySignature(q) || !errors.Is(err, tc.want) || nonce != "" {
			t.Errorf("%s: %q %v, want %v", tc.name, nonce, err, tc.want)
		}
	}
	if _, err := Verify(r, []byte("amount=4201"), key, now, time.Minute); !errors.Is(err, ErrSignature) {
		t.Fatalf("changed body: %v", err)
	}
}
