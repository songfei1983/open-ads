//go:build draftlive

package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	"github.com/songfei1983/open-ads/identity/rbac"
)

// DeliveryPlan comes from trusted local provisioning, never from bid headers.
// Each seat has one immutable assignment. Prices are synthetic USD micros.
type DeliveryPlan struct {
	Win                                                                          bool
	Tenant, Publisher, Placement, Seat, Advertiser, Campaign, Line, Event, Asset rbac.ID
	Digest                                                                       [32]byte
	Epoch                                                                        uint64
	CPM, Limit                                                                   int64
}

type SyntheticDelivery struct {
	w    *PausedWorker
	plan DeliveryPlan
}

func NewSyntheticDelivery(w *PausedWorker, p DeliveryPlan) (*SyntheticDelivery, error) {
	for _, id := range []rbac.ID{p.Tenant, p.Publisher, p.Placement, p.Seat, p.Advertiser, p.Campaign, p.Line, p.Event, p.Asset} {
		if id == (rbac.ID{}) {
			return nil, rbac.ErrHidden
		}
	}
	if w == nil || !w.tenants[p.Tenant].allowed[p.Advertiser] || p.Epoch == 0 || p.Digest == ([32]byte{}) || p.CPM < 1000 || p.CPM > 10000000 || p.Limit < (p.CPM+999)/1000 || p.Limit > 1000000 {
		return nil, rbac.ErrHidden
	}
	return &SyntheticDelivery{w, p}, nil
}

func (p DeliveryPlan) fingerprint() [32]byte {
	data := []byte(fmt.Sprintf("synthetic-delivery-v1:%#v", p))
	return sha256.Sum256(data)
}

func deliveryID(id rbac.ID) string { return hex.EncodeToString(id[:]) }

// Approve requires a separate review of the exact assignment. Retry the same
// plan after an unknown commit. No existing campaign is updated.
func (d *SyntheticDelivery) Approve(ctx context.Context, media, actor, reviewer string, approved DeliveryPlan) error {
	if reviewer == "" || approved != d.plan {
		return rbac.ErrHidden
	}
	_, err := d.resolve(ctx, media, actor, reviewer, nil)
	return err
}

// Snapshot resolves one request only. Never activate it globally.
func (d *SyntheticDelivery) Snapshot(ctx context.Context, media, actor string, route DeliveryPlan) (*snapshot.Manifest, error) {
	if d.plan != route {
		return nil, rbac.ErrHidden
	}
	return d.resolve(ctx, media, actor, "", nil)
}

func (d *SyntheticDelivery) resolve(parent context.Context, media, actor, reviewer string, use func(context.Context, *snapshot.Manifest)) (*snapshot.Manifest, error) {
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	p := d.plan
	var m *snapshot.Manifest
	err := d.w.access.Inventory(ctx, media, p.Publisher, "inventory.read", func(ctx context.Context, _ *sql.Tx, owner rbac.Principal) error {
		if owner.Tenant != p.Tenant || owner.Epoch != p.Epoch {
			return rbac.ErrHidden
		}
		return d.w.access.Publication(ctx, actor, p.Advertiser, "campaign.publish", func(ctx context.Context, tx *sql.Tx, a rbac.Principal) error {
			if a.Tenant != p.Tenant || a.Epoch != p.Epoch || a.Actor == owner.Actor {
				return rbac.ErrHidden
			}
			var review rbac.ID
			if reviewer != "" {
				err := d.w.access.Publication(ctx, reviewer, p.Advertiser, "creative.review", func(_ context.Context, _ *sql.Tx, r rbac.Principal) error {
					if r.Tenant != p.Tenant || r.Epoch != p.Epoch || r.Actor == a.Actor || r.Actor == owner.Actor {
						return rbac.ErrHidden
					}
					review = r.Actor
					return nil
				})
				if err != nil {
					return err
				}
			}
			var err error
			m, err = d.materialize(ctx, tx, a, owner.Actor, review)
			if err == nil && use != nil {
				use(ctx, m)
			}
			return err
		})
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

func (d *SyntheticDelivery) materialize(ctx context.Context, tx *sql.Tx, a rbac.Principal, media, review rbac.ID) (*snapshot.Manifest, error) {
	p := d.plan
	var j pausedJob
	if err := j.claim(ctx, tx, a, p.Advertiser, p.Event[:]); err != nil {
		return nil, err
	}
	if !j.ack || !bytes.Equal(j.asset, p.Asset[:]) || !bytes.Equal(j.digest, p.Digest[:]) || bytes.Equal(j.campaign, p.Campaign[:]) {
		return nil, rbac.ErrHidden
	}
	if err := d.w.files.Verify(ctx, deliveryID(p.Tenant), j.ref, hex.EncodeToString(j.digest)); err != nil {
		return nil, rbac.ErrUnavailable
	}
	store := d.w.tenants[p.Tenant].store
	payload, err := store.publishedPayload(ctx, tx, "campaign", j.campaign)
	if err != nil || !bytes.Equal(payload, j.payload) {
		return nil, rbac.ErrUnavailable
	}
	key, value := j.cacheEntry(a, p.Advertiser)
	if err := d.w.cachePaused(ctx, key, value, true); err != nil {
		return nil, err
	}
	if err := p.ensure(ctx, tx, store, a.Actor, media, review); err != nil {
		return nil, err
	}
	return p.load(ctx, tx, j)
}

func (p DeliveryPlan) ensure(ctx context.Context, tx *sql.Tx, s *SQLStore, actor, media, review rbac.ID) error {
	hash := p.fingerprint()
	var saved, by, owner, approved []byte
	var revoked sql.NullTime
	err := tx.QueryRowContext(ctx, `SELECT plan_hash,actor_id,media_actor,reviewer_id,revoked_at FROM synthetic_delivery WHERE tenant_id=? AND seat_id=? FOR UPDATE`, p.Tenant[:], p.Seat[:]).Scan(&saved, &by, &owner, &approved, &revoked)
	if err == nil {
		if revoked.Valid || !bytes.Equal(hash[:], saved) || !bytes.Equal(actor[:], by) || !bytes.Equal(media[:], owner) || review != (rbac.ID{}) && !bytes.Equal(review[:], approved) {
			return rbac.ErrHidden
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if review == (rbac.ID{}) {
		return rbac.ErrHidden
	}
	_, err = s.insertCampaign(ctx, tx, Campaign{ID: deliveryID(p.Campaign), AdvertiserID: deliveryID(p.Advertiser), Status: "active", StartsAt: time.Now().UTC()})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO line_item(tenant_id,line_item_id,campaign_id,status,currency,bid_cpm_micros,daily_budget_micros,lifetime_budget_micros,targeting_version,version,updated_at) VALUES (?,?,?,'active','USD',?,?,?,1,1,UTC_TIMESTAMP(6))`, p.Tenant[:], p.Line[:], p.Campaign[:], p.CPM, p.Limit, p.Limit)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO budget_account(tenant_id,line_item_id,budget_scope,period_start,currency,budget_limit_micros,spent_micros,leased_micros,version,updated_at) VALUES (?,?,'daily',UTC_DATE(),'USD',?,0,0,1,UTC_TIMESTAMP(6)),(?,?,'lifetime','1970-01-01','USD',?,0,0,1,UTC_TIMESTAMP(6))`, p.Tenant[:], p.Line[:], p.Limit, p.Tenant[:], p.Line[:], p.Limit)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_delivery(tenant_id,publisher_id,seat_id,advertiser_id,campaign_id,line_id,source_event,asset_id,epoch,actor_id,reviewer_id,media_actor,plan_hash,approved_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,UTC_TIMESTAMP(6))`, p.Tenant[:], p.Publisher[:], p.Seat[:], p.Advertiser[:], p.Campaign[:], p.Line[:], p.Event[:], p.Asset[:], p.Epoch, actor[:], review[:], media[:], hash[:])
	return err
}

func (p DeliveryPlan) load(ctx context.Context, tx *sql.Tx, j pausedJob) (*snapshot.Manifest, error) {
	var meta domain.AssetMeta
	var size int
	var start time.Time
	err := tx.QueryRowContext(ctx, `SELECT u.width_px,u.height_px,u.size_bytes,u.mime_type,c.starts_at
FROM synthetic_delivery d
JOIN campaign c ON c.tenant_id=d.tenant_id AND c.campaign_id=d.campaign_id AND c.advertiser_id=d.advertiser_id
JOIN line_item l ON l.tenant_id=c.tenant_id AND l.campaign_id=c.campaign_id AND l.line_item_id=d.line_id
JOIN synthetic_upload_receipt u ON u.tenant_id=d.tenant_id AND u.advertiser_id=d.advertiser_id AND u.asset_id=d.asset_id AND u.actor_id<>d.reviewer_id
WHERE d.tenant_id=? AND d.publisher_id=? AND d.seat_id=? AND d.advertiser_id=? AND d.campaign_id=? AND d.line_id=? AND d.source_event=? AND d.asset_id=? AND d.epoch=?
AND c.status='active' AND c.version=1 AND c.ends_at IS NULL AND l.version=1 AND l.status='active' AND l.currency='USD'
AND l.bid_cpm_micros=? AND l.daily_budget_micros=? AND l.lifetime_budget_micros=?
AND (SELECT COUNT(*) FROM budget_account b WHERE b.tenant_id=d.tenant_id AND b.line_item_id=d.line_id AND b.currency='USD' AND b.budget_limit_micros=? AND b.spent_micros<b.budget_limit_micros
AND ((b.budget_scope='daily' AND b.period_start=UTC_DATE()) OR (b.budget_scope='lifetime' AND b.period_start='1970-01-01')))=2 FOR UPDATE`,
		p.Tenant[:], p.Publisher[:], p.Seat[:], p.Advertiser[:], p.Campaign[:], p.Line[:], p.Event[:], p.Asset[:], p.Epoch, p.CPM, p.Limit, p.Limit, p.Limit).Scan(&meta.Width, &meta.Height, &size, &meta.MIMEType, &start)
	if err != nil {
		return nil, err
	}
	meta.AssetRef = j.ref
	meta.Hash = hex.EncodeToString(j.digest)
	meta.Host = "example.test"
	meta.LandingURL = "https://example.test/landing"
	meta.SizeKB = (size + 1023) / 1024
	c, l, a := deliveryID(p.Campaign), deliveryID(p.Line), deliveryID(p.Asset)
	hash := p.fingerprint()
	m := &snapshot.Manifest{Version: "synthetic-" + hex.EncodeToString(hash[:]),
		Campaigns: map[string]domain.Campaign{c: {ID: c, Active: true, StartsAt: start, LineItemIDs: []string{l}}},
		LineItems: map[string]domain.LineItem{l: {ID: l, Active: true, CampaignID: c, CreativeIDs: []string{a}, Currency: "USD", BidCPMMicros: p.CPM, SiteDomain: meta.Host, BannerWidth: meta.Width, BannerHeight: meta.Height, BudgetScopes: []string{"daily", "lifetime"}}},
		Creatives: map[string]domain.Creative{a: {ID: a, Active: true, AssetMeta: meta}}}
	if err := snapshot.Validate(m); err != nil {
		return nil, err
	}
	return m, nil
}
