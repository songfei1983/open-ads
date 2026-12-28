package auction_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/auction"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
)

func TestPerEndpointQPSLimitSkipsBidderWithoutCountingAsError(t *testing.T) {
	server, calls := bidder(t, 2.0, nil)
	endpoint := endpoint("018f7a3b2c9d7e1fa3b4c5d6e7f89010", 10, server.URL)
	endpoint.QPSLimit = 1
	manifest := manifestFor(endpoint)
	metrics := &observability.Metrics{}
	engine := auction.NewEngine(metrics, nil, auction.AllowPrivateTargets())

	first := engine.Run(context.Background(), manifest, request())
	if !first.Filled {
		t.Fatalf("first request should consume the bucket: %+v", first)
	}
	second := engine.Run(context.Background(), manifest, request())
	if second.Filled || !contains(second.Rejections, "dsp_qps_limited") {
		t.Fatalf("second request should be throttled: %+v", second)
	}
	if calls.Load() != 1 {
		t.Fatalf("throttled endpoint must not receive the request; calls=%d", calls.Load())
	}

	recorder := httptest.NewRecorder()
	metrics.Handler(recorder, httptest.NewRequestWithContext(t.Context(), "GET", "/metrics", nil))
	body := recorder.Body.String()
	for _, expected := range []string{
		"open_ads_ssp_dsp_qps_limited_total 1\n",
		"open_ads_ssp_dsp_calls_total 1\n",
		"open_ads_ssp_dsp_errors_total 0\n",
		"open_ads_ssp_dsp_timeouts_total 0\n",
	} {
		if !strings.Contains(body, expected) {
			t.Fatalf("metrics output missing %q", expected)
		}
	}
}
