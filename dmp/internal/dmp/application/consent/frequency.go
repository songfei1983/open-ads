//go:build consentlive && frequencylive

package consent

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"github.com/songfei1983/open-ads/identity"
)

// Frequency is trusted local DMP configuration for one synthetic opportunity.
// Subject is an opaque DMP reference, never a user-supplied identifier.
type Frequency struct {
	Subject                             [32]byte
	Seat, Opportunity, Auction, Imp     [16]byte
	Generation, Policy, Revision, Epoch uint64
	Until                               time.Time
}

// FrequencyScope keeps the withdrawal key stable across seat and opportunity
// changes. Only the seat-specific pseudonym is intended for future delivery.
func (a *Synthetic) FrequencyScope(f Frequency) (identity.ConsentScope, error) {
	var s identity.ConsentScope
	for _, v := range [][16]byte{f.Seat, f.Opportunity, f.Auction, f.Imp} {
		if v == ([16]byte{}) {
			return s, ErrDenied
		}
	}
	if f.Subject == ([32]byte{}) || f.Generation == 0 || f.Policy == 0 || f.Revision == 0 || f.Epoch == 0 || f.Until.Year() < 1970 || f.Until.Year() > 2261 || f.Until.Nanosecond()%1000 != 0 {
		return s, ErrDenied
	}
	s = identity.ConsentScope{Tenant: a.authority.tenant, Provider: "synthetic", Region: "test", Recipient: fmt.Sprintf("dsp-%x", f.Seat), Purpose: "frequency", KeyID: a.authority.keyID, PolicyVersion: f.Policy, ConsentRevision: f.Revision, DenyEpoch: f.Epoch}
	s.SubjectRef = fmt.Sprintf("%x", f.Subject)
	s.RequestBinding = frequencyHash("request", fmt.Sprintf("%s/%s/%s/%x/%x/%x/%d/%d/%d/%d/%d", s.Tenant, s.Recipient, s.SubjectRef, f.Opportunity, f.Auction, f.Imp, f.Generation, f.Policy, f.Revision, f.Epoch, f.Until.UnixMicro()))
	seatRef := frequencyHash("seat", s.Tenant+"/"+s.Recipient+"/"+s.SubjectRef)
	s.NormalizedDigest = frequencyHash("payload", s.RequestBinding+"/"+seatRef)
	return s, nil
}
func frequencyHash(domain, value string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("open-ads/frequency/v1/"+domain+"\x00"+value)))
}

// GrantFrequency inserts an immutable, short-lived grant. No network route.
func (a *Synthetic) GrantFrequency(ctx context.Context, f Frequency) error {
	s, err := a.FrequencyScope(f)
	if err != nil || f.Until.After(a.authority.now().Add(time.Minute)) {
		return ErrDenied
	}
	return a.provision(ctx, s, f.Until.UTC())
}
