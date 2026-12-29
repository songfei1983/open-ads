//go:build draftlive

package http

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/songfei1983/open-ads/identity/requestauth"
)

// SyntheticWinner accepts only callbacks from the isolated seat for this line.
func (s *Server) SyntheticWinner(line string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("POST /openrtb2/bid", s.SyntheticBidLoss(line))
	mux.HandleFunc("GET /rtb/v1/win/{bid_id}", func(w http.ResponseWriter, r *http.Request) {
		if !s.allowSyntheticNotice(r, line, "price") {
			w.WriteHeader(403)
			return
		}
		s.Handler().ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /rtb/v1/billable/{bid_id}", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil || !s.authorizedCharge(r, line, body) {
			w.WriteHeader(403)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		s.Handler().ServeHTTP(w, r)
	})
	return mux
}

func (s *Server) authorizedCharge(r *http.Request, line string, body []byte) bool {
	seat, ok := s.inboundSeats[r.Header.Get(requestauth.HeaderSeatID)]
	if !ok || seat.APIKey == "" || r.URL.RawQuery != "" || !inboundSeatIPAllowed(seat, r.RemoteAddr) {
		return false
	}
	now := time.Now().UTC()
	nonce, err := requestauth.Verify(r, body, []byte(seat.APIKey), now, s.cfg.InboundSignatureTTL)
	if err != nil {
		return false
	}
	var b billableNotice
	if json.Unmarshal(body, &b) != nil || b.BidID != r.PathValue("bid_id") || b.EventID == "" || b.SourceEventKey == "" {
		return false
	}
	return s.matchesCharge(b, line, now) && s.acceptInboundSeatNonce(seat.SeatID, nonce, now)
}

func (s *Server) matchesCharge(b billableNotice, line string, now time.Time) bool {
	c, err := s.tokenCodec.Open(b.ReservationRef, now)
	if err != nil || c.TenantID != s.cfg.AdminTenantID || c.LineItemID != line || c.ReservationID == "" {
		return false
	}
	return c.BidID == b.BidID && c.AuctionID == b.AuctionID && c.ImpressionID == b.ImpID && c.Currency == b.Currency && c.ReservedMicros == b.AmountMicros
}
