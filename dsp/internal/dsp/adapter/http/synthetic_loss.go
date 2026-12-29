//go:build budgetprobe || draftlive

package http

import (
	"net/http"
	"net/url"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
)

// SyntheticBidLoss exposes one provisioned seat and one immutable advertiser line.
// The seat secret is unique to the tenant and organization. Never mount the raw mux alongside it.
func (s *Server) SyntheticBidLoss(line string) http.Handler {
	if s.tokenCodec == nil || s.reserver == nil || s.settlementStore == nil || len(s.inboundSeats) != 1 || line == "" || s.cfg.AdminTenantID == "" {
		return http.NotFoundHandler()
	}
	mux := http.NewServeMux()
	mux.Handle("POST /openrtb2/bid", s.Handler())
	mux.HandleFunc("GET /rtb/v1/loss/{bid_id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.allowSyntheticNotice(r, line, "reason") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		s.Handler().ServeHTTP(w, r)
	})
	return mux
}

func (s *Server) allowSyntheticNotice(r *http.Request, line, field string) bool {
	if r.Method != "GET" || r.ContentLength != 0 || len(r.TransferEncoding) > 0 {
		return false
	}
	seat, ok := s.inboundSeats[r.Header.Get(requestauth.HeaderSeatID)]
	if !ok || seat.APIKey == "" || !inboundSeatIPAllowed(seat, r.RemoteAddr) {
		return false
	}
	ref, ok := syntheticRef(r, field)
	if !ok {
		return false
	}
	now := time.Now().UTC()
	nonce, err := requestauth.Verify(r, nil, []byte(seat.APIKey), now, s.cfg.InboundSignatureTTL)
	if err != nil {
		return false
	}
	c, err := s.tokenCodec.Open(ref, now)
	return err == nil && c.TenantID == s.cfg.AdminTenantID && c.LineItemID == line && c.BidID == r.PathValue("bid_id") && c.ReservationID != "" && s.acceptInboundSeatNonce(seat.SeatID, nonce, now)
}

func syntheticRef(r *http.Request, field string) (string, bool) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(q["ref"]) != 1 || len(q[field]) > 1 || len(q) != 1+len(q[field]) {
		return "", false
	}
	return q.Get("ref"), true
}
