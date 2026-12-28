package auction_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/auction"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
)

type noticeTransport func(*http.Request) (*http.Response, error)

func (f noticeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNoticeRetryContract(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		safe                 bool
		first, second, calls int
		success              bool
	}{
		{"timeout", true, 0, 200, 2, true},
		{"unavailable", true, 503, 204, 2, true},
		{"exhausted", true, 503, 503, 2, false},
		{"legacy", false, 0, 200, 1, false},
		{"conflict", true, 409, 200, 1, false},
		{"cancel", true, -1, 200, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var calls int
			m := &observability.Metrics{}
			var output strings.Builder
			e := &auction.Engine{Metrics: m, NoticeTimeout: 10 * time.Millisecond,
				Logger: slog.New(slog.NewJSONHandler(&output, nil))}
			e.NoticeClient = &http.Client{Transport: noticeTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Header.Get("X-Notice-ID") != "stable" || r.URL.String() != "https://dsp.test/win?ref=token" {
					t.Error("request changed")
				}
				code := tc.first
				if calls > 1 {
					code = tc.second
				}
				if code == -1 {
					cancel()
					return nil, context.Canceled
				}
				if code == 0 {
					<-r.Context().Done()
					return nil, r.Context().Err()
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(""))}, nil
			})}
			e.Notify(ctx, auction.Outcome{Notices: []auction.Notice{{URL: "https://dsp.test/win?ref=token", NoticeID: "stable", ReplaySafe: tc.safe}}})
			if calls != tc.calls {
				t.Fatalf("got %d attempts", calls)
			}
			checkNoticeMetrics(t, m, output.String(), tc.success, tc.calls)

		})
	}
}

func checkNoticeMetrics(t *testing.T, m *observability.Metrics, output string, success bool, calls int) {
	t.Helper()
	w := httptest.NewRecorder()
	m.Handler(w, nil)
	sent, failed, retries := "0", "1", "0"
	if strings.Contains(output, "ref=token") || strings.Contains(output, "DSP notice retry delivered") != success {
		t.Fatalf("unexpected retry log: %s", output)
	}
	if success {
		sent, failed = "1", "0"
	}
	if calls == 2 {
		retries = "1"
	}
	for _, metric := range []string{"notices_sent_total " + sent, "notices_failed_total " + failed, "notice_retries_total " + retries} {
		if !strings.Contains(w.Body.String(), "open_ads_ssp_"+metric+"\n") {
			t.Errorf("missing %s", metric)
		}
	}
}
