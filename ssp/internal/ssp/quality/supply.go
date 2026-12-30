package quality

import (
	"slices"
	"time"

	"github.com/songfei1983/open-ads/identity/schain"
)

type Trust string

const (
	Unverified   Trust = "unknown"
	Authorized   Trust = "authorized"
	Unauthorized Trust = "unauthorized"
)

type Finding struct {
	Exception       Exception
	Scope           Scope
	State           Trust
	Version         uint64
	Evidence        Ref
	AsOf, ExpiresAt time.Time
}

func (f Finding) valid(scope Scope, now time.Time) bool {
	return scope.valid() && f.Scope == scope && f.Evidence != (Ref{}) && f.Version != 0 &&
		(f.State == Authorized || f.State == Unauthorized) && !f.AsOf.IsZero() && !now.Before(f.AsOf) && now.Before(f.ExpiresAt) && f.ExpiresAt.Sub(f.AsOf) <= maxAge
}

// SupplyCache must only consult local normalized records. No network on a bid.
type SupplyCache interface {
	Check(Scope, schain.Report, time.Time) Finding
}

type Seller struct{ ASI, SID string }

// Manifest is trusted configuration for a single synthetic property and path.
// Ads is the publisher's authorized first hop. Sellers are exact platform/seller
// pairs from complete snapshots. Missing or incomplete lists must be nil.
type Manifest struct {
	Scope           Scope
	Version         uint64
	Evidence        Ref
	AsOf, ExpiresAt time.Time
	Path            []schain.Node
	Ads, Sellers    []Seller
}

type snapshot struct {
	finding Finding
	path    []schain.Node
}

// NewSnapshot joins the frozen allowlist once. The hot path never scans seller files.
func NewSnapshot(m Manifest) SupplyCache {
	if len(m.Path) == 0 || len(m.Path) > 16 || len(m.Ads) == 0 || len(m.Sellers) == 0 {
		return snapshot{}
	}
	return verifiedSnapshot(m)
}

// verifiedSnapshot accepts empty matches only after complete source reads.
func verifiedSnapshot(m Manifest) SupplyCache {
	f := Finding{Scope: m.Scope, Version: m.Version, Evidence: m.Evidence, AsOf: m.AsOf, ExpiresAt: m.ExpiresAt, State: Authorized}
	for i, n := range m.Path {
		seller := Seller{n.ASI, n.SID}
		if n.ASI == "" || n.SID == "" {
			return snapshot{}
		}
		if i == 0 && !slices.Contains(m.Ads, seller) || !slices.Contains(m.Sellers, seller) {
			f.State = Unauthorized
		}
	}
	return snapshot{f, slices.Clone(m.Path)}
}

func (s snapshot) Check(scope Scope, r schain.Report, now time.Time) Finding {
	f := s.finding
	if !f.valid(scope, now) || r.Origin != "source.schain" || r.Trust != "unknown" || r.Chain == nil || r.Chain.Complete != 1 || len(r.Chain.Nodes) == 0 {
		return Finding{State: Unverified}
	}
	if !slices.Equal(r.Chain.Nodes, s.path) {
		f.State = Unauthorized
	}
	return f
}
