package dmp_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/dmp"
)

func newAdapter(baseURL string, key []byte) *dmp.Adapter {
	return &dmp.Adapter{BaseURL: baseURL, TenantID: "tenant", Namespace: "publisher-account-v1",
		HMACKey: key, Timeout: time.Second, Client: &http.Client{Timeout: time.Second}}
}

func TestSubjectTokenIsNamespacedHMAC(t *testing.T) {
	adapter := newAdapter("http://127.0.0.1", []byte(strings.Repeat("k", 32)))
	first, err := adapter.SubjectToken("publisher-pseudonym")
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 64 || strings.Contains(first, "pseudonym") {
		t.Fatalf("unexpected token: %s", first)
	}
	second, err := adapter.SubjectToken("publisher-pseudonym")
	if err != nil {
		t.Error(err)
	}
	if first != second {
		t.Fatal("expected stable HMAC")
	}
	other := newAdapter("http://127.0.0.1", []byte(strings.Repeat("k", 32)))
	other.Namespace = "other-namespace"
	third, err := other.SubjectToken("publisher-pseudonym")
	if err != nil {
		t.Error(err)
	}
	if third == first {
		t.Fatal("namespace must be part of the token derivation")
	}
}

func TestResolveSendsOnlyHMACToken(t *testing.T) {
	var received map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		if _, err := w.Write([]byte(`{"request_id":"018f7a3b2c9d7e1fa3b4c5d6e7f89070","segments":[{"id":"seg-1","name":"Golf"}]}`)); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	adapter := newAdapter(server.URL, []byte(strings.Repeat("k", 32)))
	segments, err := adapter.Resolve(t.Context(), "018f7a3b2c9d7e1fa3b4c5d6e7f89070", "raw-publisher-pseudonym", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(segments) != 1 || segments[0].ID != "seg-1" {
		t.Fatalf("unexpected segments: %+v", segments)
	}
	tokenValue, _ := received["subject_token"].(string)
	if len(tokenValue) != 64 || strings.Contains(tokenValue, "raw-publisher-pseudonym") {
		t.Fatalf("raw pseudonym leaked to the DMP: %v", received["subject_token"])
	}
	if received["namespace"] != "publisher-account-v1" {
		t.Fatalf("unexpected namespace: %v", received["namespace"])
	}
}

func TestResolveFailsClosed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	adapter := newAdapter(server.URL, []byte(strings.Repeat("k", 32)))
	if _, err := adapter.Resolve(t.Context(), "req", "pseudonym", 10); err == nil {
		t.Fatal("expected fail-closed error on DMP 503")
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		if _, err := w.Write([]byte(`{"segments":[]}`)); err != nil {
			t.Error(err)
		}
	}))
	defer slow.Close()
	adapter = newAdapter(slow.URL, []byte(strings.Repeat("k", 32)))
	adapter.Timeout = 5 * time.Millisecond
	if _, err := adapter.Resolve(t.Context(), "req", "pseudonym", 10); err == nil {
		t.Fatal("expected fail-closed error on DMP timeout")
	}
}

func TestResolveSkipsWithoutIdentityOrConfiguration(t *testing.T) {
	adapter := newAdapter("http://127.0.0.1:1", []byte(strings.Repeat("k", 32)))
	segments, err := adapter.Resolve(t.Context(), "req", "", 10)
	if err != nil || len(segments) != 0 {
		t.Fatalf("expected no lookup without identity: %v %v", segments, err)
	}
	disabled := &dmp.Adapter{}
	if segments, err := disabled.Resolve(t.Context(), "req", "pseudonym", 10); err != nil || len(segments) != 0 {
		t.Fatalf("expected no lookup when disabled")
	}
}

func TestResolveConsumesChunkedTLSResponse(t *testing.T) {
	var connections atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		if _, err := fmt.Fprint(w, `{"segments":[{"id":"seg-1"}]}`); err != nil {
			t.Error(err)
		}
		w.(http.Flusher).Flush()
		time.Sleep(time.Millisecond)
		if _, err := fmt.Fprint(w, "\n"); err != nil {
			t.Error(err)
		}
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	server.StartTLS()
	defer server.Close()
	adapter := newAdapter(server.URL, []byte(strings.Repeat("k", 32)))
	adapter.Client = server.Client()
	defer adapter.Client.CloseIdleConnections()
	for range 10 {
		segments, err := adapter.Resolve(t.Context(), "request", "pseudonym", 10)
		if err != nil || len(segments) != 1 {
			t.Fatalf("resolve %v", err)
		}
	}
	if connections.Load() != 1 {
		t.Fatalf("opened %d TLS connections for 10 resolves", connections.Load())
	}
}

func TestResolveRejectsTrailingAndOversizedResponse(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{name: "trailing JSON", body: `{"segments":[]} {}`},
		{name: "oversized whitespace", body: `{"segments":[]}` + strings.Repeat(" ", 1<<20)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if _, err := fmt.Fprint(w, tc.body); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			adapter := newAdapter(server.URL, []byte(strings.Repeat("k", 32)))
			if _, err := adapter.Resolve(t.Context(), "request", "pseudonym", 10); err == nil {
				t.Fatal("invalid DMP response accepted")
			}
		})
	}
}

func TestResolveCanceledOrInvalidTarget(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	defer s.Close()
	a := newAdapter(s.URL, []byte(strings.Repeat("k", 31)))
	if token, err := a.SubjectToken("user"); err == nil || token != "" {
		t.Fatal("short key issued a token")
	}
	a.HMACKey = append(a.HMACKey, 'k')
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if segments, err := a.Resolve(ctx, "req", "user", 1); !errors.Is(err, dmp.ErrUnavailable) || segments != nil {
		t.Fatalf("canceled: %v %v", segments, err)
	}
	a.BaseURL = "http://%zz"
	if segments, err := a.Resolve(t.Context(), "req", "user", 1); !errors.Is(err, dmp.ErrUnavailable) || segments != nil {
		t.Fatalf("invalid URL: %v %v", segments, err)
	}
	if calls.Load() != 0 {
		t.Fatal("unexpected identity lookup")
	}
}
