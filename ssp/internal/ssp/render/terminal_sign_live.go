//go:build frequencylive

package render

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	p "github.com/songfei1983/open-ads/identity/frequencyproof"
)

func readID(dst *p.ID, v string) bool {
	if len(v) != 32 {
		return false
	}
	_, err := hex.Decode(dst[:], []byte(v))
	return err == nil && hex.EncodeToString(dst[:]) == v
}

// Registration projects the trusted SSP registration, never SDK fields.
func (s FrequencyScope) Registration(issuer p.ID) (p.Scope, error) {
	o, c := s.opportunity(), s.Expected
	r := p.Route{Issuer: issuer, Opportunity: o.ID, Hold: o.Hold, Generation: o.Generation, Policy: o.Policy, Latest: o.Latest.UnixNano(), Upper: o.Upper.UnixNano()}
	if !readID(&r.Tenant, c.TenantID) || !readID(&r.Seat, c.DSPEndpointID) || !readID(&r.Auction, c.AuctionID) || !readID(&r.Imp, c.ImpID) || !readID(&r.Bid, c.BidID) {
		return p.Scope{}, errScope
	}
	return p.Scope{Route: r, Source: o.Source, Binding: o.Binding, Claims: o.Scope, Deadline: o.Deadline.UnixNano()}, nil
}

// SignTerminal uses the issuer's private configuration. A nil clock can
// only read an existing terminal, never advance the seal.
func (t Tracker) SignTerminal(ctx context.Context, s FrequencyScope, issuer p.ID, key ed25519.PrivateKey) ([]byte, error) {
	scope, err := s.Registration(issuer)
	if err != nil || len(key) != ed25519.PrivateKeySize {
		return nil, errScope
	}
	terminal, err := t.SealFrequency(ctx, s, nil)
	if err != nil {
		return nil, err
	}
	fact := p.Fact{Scope: scope, At: terminal.At.UnixNano(), Kind: p.Accepted}
	if terminal.Absent {
		fact.Kind = p.Absent
		id := sha256.Sum256(append([]byte("frequency/absent/v1\x00"), scope.Hold[:]...))
		copy(fact.Event[:], id[:16])
	} else if !readID(&fact.Event, terminal.EventID) {
		return nil, errScope
	}
	body := fact.Input()
	return append(body, ed25519.Sign(key, body)...), nil
}
