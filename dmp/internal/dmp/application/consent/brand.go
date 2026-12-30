//go:build consentlive && qualitylive

package consent

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"github.com/songfei1983/open-ads/identity"
	"time"
)

// Brand is an immutable trusted single-imp snapshot, never decoded from a
// media request. It has no user or audience identifier.
type Brand struct {
	Auction, Imp, Advertiser, Property                       [16]byte
	Content, Classification, Supply, Policy, Revision, Epoch uint64
	Outcome                                                  string
	Until                                                    time.Time
}

func (b Brand) body() string {
	switch b.Outcome {
	case "allow", "review", "block":
		return `{"v":1,"outcome":"` + b.Outcome + `"}`
	default:
		return ""
	}
}

func brandHash(domain, value string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte("open-ads/brand/v1/"+domain+"\x00"+value)))
}

// BrandScope uses fixed-width IDs, validated tenant names and decimal
// versions. Neither a changed result nor a new revision clears a tombstone.
func (a *Synthetic) BrandScope(b Brand) (identity.ConsentScope, error) {
	var s identity.ConsentScope
	for _, id := range [][16]byte{b.Auction, b.Imp, b.Advertiser, b.Property} {
		if id == ([16]byte{}) {
			return s, ErrDenied
		}
	}
	if b.Supply == 0 || b.Content == 0 || b.Classification == 0 || b.Policy == 0 || b.Revision == 0 || b.Epoch == 0 || b.body() == "" || b.Until.IsZero() {
		return s, ErrDenied
	}
	s = identity.ConsentScope{Tenant: a.authority.tenant, Provider: "synthetic", Region: "test", Recipient: "dsp-brand-a", Purpose: "brand_disclosure", KeyID: a.authority.keyID, PolicyVersion: b.Policy, ConsentRevision: b.Revision, DenyEpoch: b.Epoch}
	s.SubjectRef = brandHash("opportunity", fmt.Sprintf("%s/%x/%x/%x", s.Tenant, b.Auction, b.Imp, b.Advertiser))
	s.RequestBinding = brandHash("request", fmt.Sprintf("%s/%s/%s/%x/%d/%d/%d/%d/%d", s.Purpose, s.Recipient, s.SubjectRef, b.Property, b.Content, b.Classification, b.Supply, b.Policy, b.Until.UTC().UnixMicro()))
	s.NormalizedDigest = brandHash("result", s.RequestBinding+"/"+b.body())
	return s, nil
}

func (a *Synthetic) GrantBrand(ctx context.Context, b Brand, expiry time.Time) error {
	s, err := a.BrandScope(b)
	if err != nil {
		return err
	}
	if b.Until.Before(expiry) {
		expiry = b.Until
	}
	if limit := a.authority.now().Add(time.Minute); expiry.After(limit) {
		expiry = limit
	}
	return a.provision(ctx, s, expiry.UTC().Truncate(time.Microsecond))
}

// BindBrand is local configuration, not a network endpoint. The exact
// immutable result must match the independently admitted decision.
func (a *Synthetic) BindBrand(b Brand, port int, server *x509.Certificate, client tls.Certificate) (*Outbound, error) {
	s, err := a.BrandScope(b)
	if err != nil || server == nil || port < 1 || port > 65535 || len(client.Certificate) == 0 {
		return nil, ErrDenied
	}
	o := a.bind(s.Recipient, port, server, client)
	o.lookup = &s
	o.base += "internal/v1/synthetic-brand/"
	o.brandBody = func(expected identity.ConsentScope) string {
		if s != expected {
			return ""
		}
		return b.body()
	}
	return o, nil
}
