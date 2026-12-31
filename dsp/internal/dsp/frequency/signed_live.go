//go:build frequencylive

package frequency

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	p "github.com/songfei1983/open-ads/identity/frequencyproof"
	"time"
)

// Pin key and scope on a trusted registration channel before receiving packet.
type signedAuthority struct {
	request Request
	scope   p.Scope
	key     ed25519.PublicKey
	packet  []byte
}

func (a signedAuthority) verified(_ context.Context, hold [32]byte, id ID) (statement, error) {
	r := a.request
	plan, err := Build(r)
	if err != nil || plan.pending.Year() > 2261 || receiptID(r, plan) != hold {
		return statement{}, ErrPlan
	}
	f, ok := p.Verify(a.key, a.scope, a.packet)
	if !ok || f.Event != id || f.Hold != hold || !matchesRoute(f.Route, r, plan) {
		return statement{}, ErrPlan
	}
	k := accepted
	if f.Kind == p.Absent {
		// Never infer coverage of DSP clock skew from a later seal timestamp.
		if f.Deadline != f.Upper {
			return statement{}, ErrPlan
		}
		k = noAcceptance
	}
	return statement{receipt: receipt{Bid: r.Bid, Generation: r.Generation, Proof: id, Kind: k, At: time.Unix(0, f.At).UTC()}, Hold: hold, Source: sha256.Sum256(f.Input())}, nil
}
func matchesRoute(v p.Route, r Request, plan Plan) bool {
	return v.Tenant == r.Tenant && v.Opportunity == r.Opportunity && v.Auction == r.Auction && v.Imp == r.Imp && v.Bid == r.Bid.Bid && v.Generation == r.Generation && v.Policy == r.PolicyVersion && v.Latest == r.Earliest.UnixNano() && v.Upper == plan.until.UnixNano()
}
