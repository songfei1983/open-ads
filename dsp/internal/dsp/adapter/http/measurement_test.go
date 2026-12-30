//go:build measurementlive

package http_test

import (
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	adapter "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/identity/schain"
)

func TestSignedContextBoundary(t *testing.T) {
	s := adapter.NewServer(&config.Config{ServiceName: "dsp", BidTimeout: time.Second, InboundSignatureTTL: time.Minute, InboundSeats: []config.InboundSeat{{SeatID: "a", APIKey: seatSecretA}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	var admitted atomic.Int32
	s.CheckSyntheticContext("", func(schain.Report) { admitted.Add(1) })
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	const good = `{"id":"0123456789abcdef0123456789abcdef","imp":[{"banner":{"h":90,"w":728},"id":"1"}]}`
	for _, tc := range []struct {
		body string
		want int
	}{
		{good, 200}, {strings.Repeat(" ", 256<<10) + good, 400}, {`{"imp":[{},{}]}`, 400}, {strings.Replace(good, `"w":728`, `"w":728,"ext":{}`, 1), 400}, {strings.Replace(good, "728", "0", 1), 400},
	} {
		req := signedSeatBidRequest(t, ts.URL, "a", seatSecretA, tc.body, time.Now())
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if resp.Body.Close() != nil || resp.StatusCode != tc.want {
			t.Fatal(resp.StatusCode)
		}
	}
	if admitted.Load() != 1 {
		t.Fatal("unexpected disclosures")
	}
}
