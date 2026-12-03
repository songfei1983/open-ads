package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestBillableUsesFreshSDKTokenAndSeparatesWrites(t *testing.T) {
	for _, tc := range []struct {
		name, sdkBody, impressionBody, want string
		impressionStatus, wantCalls         int
	}{
		{"accepted", `{"status":"filled","ad":{"event_token":"synthetic"}}`, `{"status":"accepted"}`, "accepted", 202, 2},
		{"no fill", `{"status":"no_fill","diagnostics":{"outcome":"no_fill"}}`, "", "no_fill", 0, 1},
		{"unknown no fill", `{"status":"no_fill"}`, "", "unclassified_no_fill", 0, 1},
		{"token error", `{"status":"no_fill","diagnostics":{"outcome":"token_error"}}`, "", "unclassified_no_fill", 0, 1},
		{"missing token", `{"status":"filled","ad":{}}`, "", "unexpected_response", 0, 1},
		{"invalid SDK", `{"status":"filled"} trailing`, "", "unexpected_response", 0, 1},
		{"duplicate is visible", `{"status":"filled","ad":{"event_token":"synthetic"}}`, `{"status":"duplicate"}`, "duplicate", 200, 2},
		{"impression error", `{"status":"filled","ad":{"event_token":"synthetic"}}`, `{}`, "unexpected_response", 503, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.URL.Path == "/sdk/v1/ad-requests" {
					if r.Header.Get("Origin") != "https://synthetic.test" {
						t.Error("SDK origin missing")
					}
					_, _ = io.WriteString(w, tc.sdkBody)
					return
				}
				var body map[string]string
				if r.URL.Path != "/sdk/v1/impressions" || json.NewDecoder(r.Body).Decode(&body) != nil || body["event_token"] != "synthetic" {
					t.Error("impression did not use the SDK token")
				}
				w.WriteHeader(tc.impressionStatus)
				_, _ = io.WriteString(w, tc.impressionBody)
			}))
			defer server.Close()
			client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
			}}}
			defer client.CloseIdleConnections()
			start := time.Now()
			result := schedule(start, start.Add(time.Second), func() sample { return probeBillable(client, "{}", "https://synthetic.test") })
			if result.outcome != tc.want || calls != tc.wantCalls || result.writtenAt.IsZero() {
				t.Fatalf("unexpected billable result: outcome=%s calls=%d", result.outcome, calls)
			}
			wantStage := "sdk"
			if tc.wantCalls == 2 {
				wantStage = "impression"
			}
			if result.stage != wantStage {
				t.Fatalf("stage = %q, want %q", result.stage, wantStage)
			}
			if tc.wantCalls == 2 && (result.impressionWrittenAt.Before(result.writtenAt) || result.impressionElapsed <= 0) {
				t.Fatal("impression write was not separately measured")
			}
			report, err := json.Marshal(summarizeBillable([]sample{result}, start, time.Second))
			if err != nil || strings.Contains(string(report), "synthetic") {
				t.Fatal("report exposed request material")
			}
		})
	}
}

func TestBillableTimeoutKeepsItsStage(t *testing.T) {
	for _, stage := range []string{"sdk", "impression"} {
		t.Run(stage, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				calls++
				if stage == "sdk" || calls == 2 {
					return nil, os.ErrDeadlineExceeded
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"status":"filled","ad":{"event_token":"private-token"}}`))}, nil
			})}
			result := probeBillable(client, "{}", "")
			if result.stage != stage || result.transport != "timeout" {
				t.Fatalf("wrong timeout classification: stage=%s transport=%s", result.stage, result.transport)
			}
			stages, errors := stageCounts([]sample{result})
			if stages[stage]["transport_error"] != 1 || errors[stage]["timeout"] != 1 {
				t.Fatal("lost stage-specific timeout")
			}
		})
	}
}

func TestBillableSummaryKeepsMinuteAndBoundaryFailures(t *testing.T) {
	start := time.Now()
	samples := []sample{
		{dispatchAt: start, sdkElapsed: time.Millisecond, impressionElapsed: 2 * time.Millisecond, impressionWrittenAt: start.Add(time.Millisecond), outcome: "accepted"},
		{dispatchAt: start.Add(time.Minute), sdkElapsed: 3 * time.Millisecond, outcome: "no_fill"},
		{dispatchAt: start.Add(119 * time.Second), sdkElapsed: time.Millisecond, impressionElapsed: time.Millisecond, impressionWrittenAt: start.Add(121 * time.Second), outcome: "duplicate"},
	}
	report := summarizeBillable(samples, start, 2*time.Minute)
	if report["impression_written"] != 2 || report["impression_written_after_window"] != 1 {
		t.Fatal("lost impression boundary information")
	}
	minutes := report["minutes"].([]map[string]any)
	if len(minutes) != 2 || minutes[1]["outcomes"].(map[string]int)["no_fill"] != 1 {
		t.Fatal("minute summary hid failures")
	}
}
