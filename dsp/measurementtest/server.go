//go:build measurementlive

// Package measurementtest exposes the isolated DSP HTTP entry for workspace tests.
package measurementtest

import (
	adapter "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/identity/schain"
	"log/slog"
	"net/http"
	"time"
)

func Bidder(log *slog.Logger, key, allowed string, observe func(schain.Report)) http.Handler {
	s := adapter.NewServer(&config.Config{ServiceName: "dsp", BidTimeout: 50 * time.Millisecond, InboundSignatureTTL: time.Minute, InboundSeats: []config.InboundSeat{{SeatID: "synthetic", APIKey: key}}}, log)
	s.CheckSyntheticContext(allowed, observe)
	s.SetReady(true)
	mux := http.NewServeMux()
	mux.Handle("POST /openrtb2/bid", s.Handler())
	return mux
}
