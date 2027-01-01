//go:build frequencylive && consentlive && frequencybridge && budgetpair

package decision

import (
	"context"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
)

// SyntheticBanner uses the real fixture selection and rendering, but never
// publishes its temporary IDs or allows a second candidate to spend.
type SyntheticBanner struct {
	Fixture                 FixtureDecisioner
	Auction, Bid, Imp, Line string
	Issue                   func(context.Context, []lease.Demand) (lease.Reservation, error)
}

func (b SyntheticBanner) Decide(ctx context.Context, r Request) (Response, error) {
	f := b.Fixture
	if b.Auction == "" || b.Auction != r.ID || b.Issue == nil || f.TokenCodec == nil || r.Video != nil || r.ImpressionCount != 1 {
		return noBid(r.ID), nil
	}
	codec := f.TokenCodec
	f.TokenCodec = nil
	f.BudgetFallback = false
	gate := &issueGate{issue: b.Issue}
	f.Reserver = gate
	result, err := f.Decide(ctx, r)
	if err != nil || result.NoBid || result.CandidateLineItemID != b.Line || result.ReservationID == "" || result.ReservationID != gate.res.ID || ctx.Err() != nil {
		return noBid(r.ID), nil
	}
	token, err := codec.Seal(lease.ReservationClaims{TenantID: f.TenantID, ReservationID: gate.res.ID, AuctionID: r.ID, BidID: b.Bid, ImpressionID: b.Imp, LineItemID: b.Line, Currency: result.Currency, ReservedMicros: int64(gate.res.Demands[0].AmountMicros), ExpiresAt: time.Now().UTC().Add(10 * time.Minute), Demands: gate.res.Demands, LeaseIDs: gate.res.LeaseIDs})
	if err != nil {
		return noBid(r.ID), nil
	}
	result.BidID, result.ImpressionID, result.ReservationToken = b.Bid, b.Imp, token
	result.WinNoticeURL, result.BillableNoticeURL, result.LossNoticeURL = noticeURLs(f.BaseNoticeURL, b.Bid, token)
	return result, nil
}

type issueGate struct {
	issue func(context.Context, []lease.Demand) (lease.Reservation, error)
	res   lease.Reservation
}

func (g *issueGate) ReserveForBid(ctx context.Context, _ string, d []lease.Demand, _ time.Time) (lease.Reservation, error) {
	if g.issue == nil || len(d) != 2 {
		return lease.Reservation{}, lease.ErrInvalidReservation
	}
	issue := g.issue
	g.issue = nil
	res, e := issue(ctx, d)
	if e != nil || len(res.Demands) != 2 {
		return lease.Reservation{}, lease.ErrInsufficientBudget
	}
	g.res = res
	return res, nil
}
func (*issueGate) Settle(string, lease.Outcome, domain.Micros, time.Time) (lease.Reservation, error) {
	return lease.Reservation{}, lease.ErrInvalidReservation
}
func (*issueGate) AvailableForBid(context.Context, string, time.Time) (domain.Micros, error) {
	return 0, lease.ErrInvalidReservation
}
