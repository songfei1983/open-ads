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
				respondBillable(t, w, r, tc.sdkBody, tc.impressionBody, tc.impressionStatus)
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

func TestViewabilityAfterAcceptedOnly(t *testing.T) {
	for _, accepted := range []bool{true, false} {
		var observations []bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			respondView(t, w, r, accepted, &observations)
		}))
		client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		}}}
		result := probeWithView(client, "{}", "", true, false)
		client.CloseIdleConnections()
		server.Close()
		if !accepted {
			if len(observations) != 0 || result.view != nil || result.outcome != "duplicate" {
				t.Fatal("unbooked view")
			}
			continue
		}
		if len(observations) != 2 || observations[0] || !observations[1] || result.view.first != "accepted" || result.view.replay != "unmatched" {
			t.Fatal("expected original verdict then opposite replay")
		}
		report, err := json.Marshal(summarizeViews([]sample{result}))
		if err != nil || strings.Contains(string(report), "private") {
			t.Fatal("token in summary")
		}
	}
}

func TestUnconfirmedViewIsNotInverted(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
	}))
	defer server.Close()
	client := &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}}
	defer client.CloseIdleConnections()
	result := sendViews(client, "token", true)
	if result.first != "unexpected_response" || result.replay != "skipped_unconfirmed" {
		t.Fatal(result)
	}
}

func respondBillable(t *testing.T, w http.ResponseWriter, r *http.Request, sdkBody, impressionBody string, impressionStatus int) {
	t.Helper()
	if r.URL.Path == "/sdk/v1/ad-requests" {
		if r.Header.Get("Origin") != "https://synthetic.test" {
			t.Error("SDK origin missing")
		}
		if _, err := io.WriteString(w, sdkBody); err != nil {
			t.Error(err)
		}
		return
	}
	var body map[string]string
	if r.URL.Path != "/sdk/v1/impressions" || json.NewDecoder(r.Body).Decode(&body) != nil || body["event_token"] != "synthetic" {
		t.Error("impression did not use the SDK token")
	}
	w.WriteHeader(impressionStatus)
	if _, err := io.WriteString(w, impressionBody); err != nil {
		t.Error(err)
	}
}

func respondView(t *testing.T, w http.ResponseWriter, r *http.Request, accepted bool, observations *[]bool) {
	t.Helper()
	if r.URL.Path == "/sdk/v1/ad-requests" {
		if _, err := io.WriteString(w, `{"status":"filled","ad":{"event_token":"private"}}`); err != nil {
			t.Error(err)
		}
		return
	}
	var payload struct {
		Token   string `json:"event_token"`
		Measure bool   `json:"measure_viewability"`
		Visible *bool  `json:"visible"`
	}
	if json.NewDecoder(r.Body).Decode(&payload) != nil || payload.Token != "private" {
		t.Error("missing SDK token")
	}
	switch r.URL.Path {
	case "/sdk/v1/impressions":
		if !payload.Measure {
			t.Error("opt-in missing")
		}
		if !accepted {
			if _, err := io.WriteString(w, `{"status":"duplicate"}`); err != nil {
				t.Error(err)
			}
			return
		}
	case "/sdk/v1/viewability":
		if payload.Visible == nil {
			t.Error("missing observation")
			return
		}
		*observations = append(*observations, *payload.Visible)
		if len(*observations) == 2 {
			if _, err := io.WriteString(w, `{"status":"unmatched"}`); err != nil {
				t.Error(err)
			}
			return
		}
	default:
		t.Error("unexpected path")
	}
	w.WriteHeader(202)
	if _, err := io.WriteString(w, `{"status":"accepted"}`); err != nil {
		t.Error(err)
	}
}
