//go:build measurementlive

package http

import (
	"context"
	"net/http"
	"slices"

	"github.com/songfei1983/open-ads/identity/schain"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/auction"
)

// SyntheticContext configures a fresh server before serving only the signed route.
func (s *Server) SyntheticContext(supply, endpoint, url, allowed string) http.Handler {
	return s.SyntheticObservedContext(supply, endpoint, url, allowed, nil)
}

// SyntheticObservedContext runs local observation only after the signed endpoint,
// placement and site checks. The observer cannot change the outbound DTO.
func (s *Server) SyntheticObservedContext(supply, endpoint, url, allowed string, observe func(schain.Report)) http.Handler {
	return s.syntheticContext(supply, endpoint, url, allowed, observe, nil)
}

func (s *Server) SyntheticAuctionContext(supply, endpoint, url, allowed string, after func(string, schain.Report)) http.Handler {
	return s.syntheticContext(supply, endpoint, url, allowed, nil, after)
}

func (s *Server) syntheticContext(supply, endpoint, url, allowed string, observe func(schain.Report), after func(string, schain.Report)) http.Handler {
	s.project = func(body []byte, id string, r *supplyRequest) int {
		if !s.cfg.RequireSupplySignature || s.cfg.DSPBidSigningSecret == "" || supply == "" || id != supply {
			return 403
		}
		report, err := schain.Read(body)
		if err != nil || r.Imp[0].Video != nil {
			return 400
		}
		if observe != nil {
			r.lookup = func(context.Context) {
				observe(cloneSupply(report))
			}
		}
		r.User, r.Device, r.Regs = nil, nil, nil
		r.TMax = 0
		r.contextual = &auction.ContextBid{Endpoint: endpoint, URL: url, Seat: "synthetic", Encode: func(id string, w, h int) ([]byte, error) {
			body, err := report.Banner(id, w, h, allowed)
			if err == nil && after != nil && r.Imp[0].ID == "1" {
				after(id, cloneSupply(report))
			}
			return body, err
		}}
		return 0
	}
	mux := http.NewServeMux()
	mux.Handle("POST /openrtb2/auction", s.Handler())
	return mux
}

func cloneSupply(report schain.Report) schain.Report {
	copyReport := report
	if report.Chain != nil {
		chain := *report.Chain
		chain.Nodes = slices.Clone(chain.Nodes)
		copyReport.Chain = &chain
	}
	return copyReport
}
