package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestProbeRecordsSuccessfulNetworkWrite(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
		}
		if _, err := io.WriteString(w, `{"status":"filled"}`); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}}
	defer client.CloseIdleConnections()
	before := time.Now()
	result := probe(client, "{}", "https://synthetic.test")
	after := time.Now()
	if result.outcome != "filled" || result.writtenAt.Before(before) || result.writtenAt.After(after) {
		t.Fatalf("successful request write was not recorded, outcome=%s", result.outcome)
	}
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
		{"expired window", now, now},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if result := probeScheduled(client, "{}", "https://example.test", tc.scheduled, tc.windowEnd); result != (sample{}) {
				t.Fatalf("expired request still produced a sample: %+v", result)
			}
		})
	}
}

func TestScheduleSendsLateRequestsWithinWindow(t *testing.T) {
	called := false
	result := schedule(time.Now().Add(-2*batchInterval), time.Now().Add(time.Second), func() sample {
		called = true
		return sample{outcome: "filled"}
	})
	if !called || result.outcome != "filled" || result.dispatchDelay < 2*batchInterval || result.dispatchAt.IsZero() {
		t.Fatalf("late in-window dispatch was lost: called=%v, delay=%v", called, result.dispatchDelay)
	}
}

func TestClassifyComponentResponses(t *testing.T) {
	for _, tc := range []struct {
		kind   string
		status int
		body   string
		want   string
	}{
		{"impression", 202, `{"status":"accepted"}`, "accepted"},
		{"impression", 200, `{"status":"duplicate"}`, "duplicate"},
		{"impression", 200, `{"status":"accepted"}`, "unexpected_response"},
		{"settlement", 204, "", "settled"},
		{"bid", 200, `{"seatbid":[{"bid":[{"id":"bid-1"}]}]}`, "bid"},
		{"bid", 200, `{"nbr":0}`, "no_bid"},
		{"bid", 200, `{"seatbid":[{"bid":[]}]}`, "unexpected_response"},
		{"resolve", 200, `{"segments":[{"id":"seg-tech-enthusiasts"}]}`, "segments"},
		{"resolve", 200, `{"segments":[{"id":"wrong"}]}`, "unexpected_response"},
		{"resolve", 200, `{"segments":[]}`, "empty"},
		{"resolve", 200, `{"segments":null}`, "unexpected_response"},
	} {
		if got := classifyResponse(tc.kind, tc.status, []byte(tc.body)); got != tc.want {
			t.Errorf("%s HTTP %d %s: outcome %s, want %s", tc.kind, tc.status, tc.body, got, tc.want)
		}
	}
}
