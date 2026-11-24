package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

type truncatedTail struct{}

func (truncatedTail) Read([]byte) (int, error) {
	return 0, io.ErrUnexpectedEOF
}

func TestProbeRequiresCompleteResponseBody(t *testing.T) {
	for _, tc := range []struct {
		name          string
		body          io.Reader
		wantOutcome   string
		wantTransport string
	}{
		{"complete", strings.NewReader(`{"status":"filled"}`), "filled", ""},
		{"truncated after JSON", io.MultiReader(strings.NewReader(`{"status":"filled"}`), truncatedTail{}), "transport_error", "truncated_response"},
		{"invalid trailing data", strings.NewReader(`{"status":"filled"} extra`), "unexpected_response", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(tc.body)}, nil
			})}
			result := probe(client, "{}", "https://example.test")
			if result.status != http.StatusOK || result.outcome != tc.wantOutcome || result.transport != tc.wantTransport {
				t.Fatalf("probe returned %+v, want status 200, outcome %q, transport %q", result, tc.wantOutcome, tc.wantTransport)
			}
		})
	}
}

func TestProbeScheduledSkipsExpiredRequests(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("expired request reached HTTP transport")
		return nil, nil
	})}
	now := time.Now()
	for _, tc := range []struct {
		name      string
		scheduled time.Time
		windowEnd time.Time
	}{
		{"expired batch", now.Add(-time.Second), now.Add(time.Minute)},
		{"expired window", now, now},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if result := probeScheduled(client, "{}", "https://example.test", tc.scheduled, tc.windowEnd); result != (sample{}) {
				t.Fatalf("expired request still produced a sample: %+v", result)
			}
		})
	}
}
