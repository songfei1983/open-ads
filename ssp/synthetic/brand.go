//go:build inventorylive && consentlive && qualitylive

package synthetic

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"github.com/songfei1983/open-ads/identity"
	"github.com/songfei1983/open-ads/identity/schain"
	q "github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
)

// ObserveBrand installs an immutable local test release for a published route.
// The callback observes a bid attempt only. Billing still requires a signed impression.
func ObserveBrand(ctx context.Context, db *sql.DB, r *Route, advertiser [16]byte, emit func(identity.BrandFrame, func() bool)) error {
	var tenant, property []byte
	err := db.QueryRowContext(ctx, `SELECT p.tenant_id,p.property_id FROM property p JOIN placement l ON l.tenant_id=p.tenant_id AND l.property_id=p.property_id
 WHERE p.tenant_id=UNHEX(?) AND l.placement_id=UNHEX(?) AND p.publisher_id=UNHEX(?) AND p.external_id='example.test'
 AND p.status='active' AND p.version=p.published_version AND l.status='active' AND l.version=l.published_version`, r.Tenant, r.Placement, r.Publisher).Scan(&tenant, &property)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	until := now.Add(time.Minute).Truncate(time.Microsecond)
	scope := q.Scope{Tenant: q.Ref(tenant), Property: q.Ref(property)}
	site := brandSite(scope, now, until)
	if err = site.Refresh(ctx, now); err != nil {
		return err
	}
	key := q.ContentKey{Scope: scope, Host: "example.test", Version: 1}
	policy := q.Suitability{Tenant: scope.Tenant, Advertiser: advertiser, Version: 3, AllowedHost: key.Host, MaxRisk: q.Low}
	publish, read := q.BrandSlot(key, policy)
	classification := q.Classification{Key: key, Taxonomy: "3.0", Category: "1", Risk: q.Moderate, Revision: 2, From: now, Until: until}
	if !publish(classification) {
		return errors.New("invalid local classification")
	}
	// Pin a separate observation-only rule revision. Its withdrawal cannot
	// change the immutable brand frame or the authorization and billing paths.
	trial := q.NewTrial(scope, q.Shadow{Version: 1, Supply: site}, q.Shadow{Version: 2, Supply: site}, now, until)
	r.Observe = func(id string, report schain.Report) {
		var auction [16]byte
		at := time.Now().UTC()
		finding := site.Check(scope, report, at)
		outcome := read(key, advertiser, at)
		n, e := hex.Decode(auction[:], []byte(id))
		if e != nil || n != 16 || finding.State != q.Authorized || outcome == q.Unknown {
			return
		}
		trial.Observe(q.Event{Scope: scope, EventRef: auction, Evidence: finding.Evidence, ObservedAt: at, Status: "accepted", Supply: report}, at)
		rollback := func() bool {
			_, current := trial.Counts()
			return current == (q.TrialCounts{Seen: 1}) && trial.Withdraw(scope, 2)
		}
		emit(identity.BrandFrame{Tenant: scope.Tenant, Property: scope.Property, Advertiser: advertiser, Auction: auction, Imp: [16]byte{15: 1}, Content: key.Version, Supply: finding.Version, Policy: policy.Version, Classification: classification.Revision, Until: until, Outcome: string(outcome)}, rollback)
	}
	return nil
}

func brandSite(scope q.Scope, at, until time.Time) *q.Site {
	path := []schain.Node{{ASI: "a.test", SID: "one", HP: 1}, {ASI: "b.test", SID: "two"}}
	release := q.Release{Scope: scope, Host: "example.test", Version: 1, Evidence: q.Ref{1}, AsOf: at, ExpiresAt: until, Ads: "a.test,one,DIRECT", Sellers: map[string]string{
		"a.test": `{"sellers":[{"seller_id":"one","seller_type":"PUBLISHER"}]}`,
		"b.test": `{"sellers":[{"seller_id":"two","seller_type":"INTERMEDIARY"}]}`}}
	return q.NewSite(scope, release.Host, path, func(context.Context) (q.Release, error) { return release, nil })
}
