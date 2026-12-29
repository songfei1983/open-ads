package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
	"github.com/songfei1983/open-ads/identity/rbac"
)

// PausedWorker consumes a single event per call on an isolated synthetic
// primary. Never run the v1 manifest publisher against this database.
type PausedWorker struct {
	*draftRegistry
	files *assets.FileStore
	cache *valkey.Client
}

func NewSyntheticPausedWorker(iam, supply, demand *sql.DB, config []DraftTenant, credentials map[string]rbac.Session, files *assets.FileStore, cache *valkey.Client) (*PausedWorker, error) {
	reg, err := newDraftRegistry(iam, supply, demand, config, credentials)
	if err != nil || files == nil || cache == nil {
		return nil, rbac.ErrUnavailable
	}
	return &PausedWorker{reg, files, cache}, nil
}

type pausedJob struct {
	event, campaign, asset, request, digest, payload []byte
	version, sequence                                uint64
	ref                                              string
	ack                                              bool
}

// Next polls only the authenticated publisher's pending events. Credentials
// must be provisioned out of band, never stored in the queue or cache.
func (w *PausedWorker) Next(ctx context.Context, token string, advertiser rbac.ID) (string, error) {
	job, err := w.run(ctx, token, advertiser, nil, false)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(job.event), nil
}

// Reconcile repairs an expired key or retries after an unknown commit.
func (w *PausedWorker) Reconcile(ctx context.Context, token string, advertiser rbac.ID, event string) error {
	id, err := uuidBytes(event)
	if err != nil {
		return rbac.ErrHidden
	}
	_, err = w.run(ctx, token, advertiser, id, false)
	return err
}

// Read never trusts cache presence as proof of a committed acknowledgement.
func (w *PausedWorker) Read(ctx context.Context, token string, advertiser rbac.ID, event string) (domain.Campaign, error) {
	id, err := uuidBytes(event)
	if err != nil {
		return domain.Campaign{}, rbac.ErrHidden
	}
	job, err := w.run(ctx, token, advertiser, id, true)
	if err != nil {
		return domain.Campaign{}, err
	}
	var campaign domain.Campaign
	if err := json.Unmarshal(job.payload, &campaign); err != nil || campaign.Active {
		return domain.Campaign{}, rbac.ErrUnavailable
	}
	return campaign, nil
}

func (w *PausedWorker) run(parent context.Context, token string, adv rbac.ID, event []byte, read bool) (pausedJob, error) {
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	var j pausedJob
	err := w.access.Publication(ctx, token, adv, "campaign.publish", func(ctx context.Context, tx *sql.Tx, p rbac.Principal) error {
		rt := w.tenants[p.Tenant]
		if !rt.allowed[adv] || rbac.ID(rt.store.tenantID) != p.Tenant {
			return rbac.ErrHidden
		}
		if err := j.claim(ctx, tx, p, adv, event); err != nil {
			return err
		}
		if read && !j.ack {
			return rbac.ErrHidden
		}
		current, err := rt.store.publishedPayload(ctx, tx, "campaign", j.campaign)
		if err != nil || !bytes.Equal(j.payload, current) {
			return rbac.ErrUnavailable
		}
		if err := w.files.Verify(ctx, hex.EncodeToString(p.Tenant[:]), j.ref, hex.EncodeToString(j.digest)); err != nil {
			return rbac.ErrUnavailable
		}
		key, value := j.cacheEntry(p, adv)
		if err := w.cachePaused(ctx, key, value, read); err != nil {
			return err
		}
		if read || j.ack {
			return nil
		}
		result, err := tx.ExecContext(ctx, `UPDATE dsp_config_outbox SET published_at=UTC_TIMESTAMP(6),next_attempt_at=NULL,last_error_sanitized=NULL
 WHERE tenant_id=? AND event_id=? AND aggregate_id=? AND aggregate_version=? AND published_at IS NULL`, p.Tenant[:], j.event, j.campaign, j.version)
		if err != nil {
			return rbac.ErrUnavailable
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return rbac.ErrUnavailable
		}
		return nil
	})
	return j, err
}

func (j *pausedJob) claim(ctx context.Context, tx *sql.Tx, p rbac.Principal, adv rbac.ID, event []byte) error {
	query := `SELECT o.event_id,r.campaign_id,r.asset_id,r.request_key,u.digest,m.payload,r.version,m.config_version,u.asset_ref,o.published_at IS NOT NULL
 FROM synthetic_publish_receipt r
 JOIN dsp_config_outbox o ON o.tenant_id=r.tenant_id AND o.event_id=r.event_id AND o.aggregate_type='campaign' AND o.aggregate_id=r.campaign_id AND o.aggregate_version=r.version
 JOIN dsp_published_config m ON m.tenant_id=r.tenant_id AND m.aggregate_type=o.aggregate_type AND m.aggregate_id=r.campaign_id AND m.aggregate_version=r.version
 JOIN tenant t ON t.tenant_id=r.tenant_id AND t.status='active'
 JOIN advertiser a ON a.tenant_id=r.tenant_id AND a.advertiser_id=r.advertiser_id AND a.status='active'
 JOIN campaign c ON c.tenant_id=r.tenant_id AND c.advertiser_id=r.advertiser_id AND c.campaign_id=r.campaign_id AND c.version=r.version AND c.status='paused'
 JOIN synthetic_upload_receipt u ON u.tenant_id=r.tenant_id AND u.advertiser_id=r.advertiser_id AND u.asset_id=r.asset_id
 JOIN synthetic_campaign_review v ON v.tenant_id=r.tenant_id AND v.advertiser_id=r.advertiser_id AND v.campaign_id=r.campaign_id AND v.version=r.version
 AND v.epoch=r.epoch AND v.asset_id=u.asset_id AND v.digest=u.digest AND v.decision='approved' AND v.reviewer_id<>r.actor_id AND v.reviewer_id<>u.actor_id
 WHERE r.tenant_id=? AND r.advertiser_id=? AND r.actor_id=? AND r.epoch=?`
	args := []any{p.Tenant[:], adv[:], p.Actor[:], p.Epoch}
	if event == nil {
		query += " AND o.published_at IS NULL AND (o.next_attempt_at IS NULL OR o.next_attempt_at<=UTC_TIMESTAMP(6)) ORDER BY o.created_at,o.event_id LIMIT 1 FOR UPDATE SKIP LOCKED"
	} else {
		query += " AND o.event_id=? FOR UPDATE"
		args = append(args, event)
	}
	err := tx.QueryRowContext(ctx, query, args...).Scan(&j.event, &j.campaign, &j.asset, &j.request, &j.digest, &j.payload, &j.version, &j.sequence, &j.ref, &j.ack)
	if errors.Is(err, sql.ErrNoRows) && event != nil {
		return rbac.ErrHidden
	}
	return err
}

func (j pausedJob) cacheEntry(p rbac.Principal, adv rbac.ID) (string, string) {
	key := fmt.Sprintf("synthetic:paused:{%x:%x}:%d:%x:%d:%x", p.Tenant, adv, p.Epoch, j.campaign, j.version, j.event)
	// Bind the payload without putting the actor, request key or object path in Valkey.
	stamp := sha256.Sum256([]byte(fmt.Sprintf("%s/%x/%x/%x/%x/%d", key, p.Actor, j.request, j.asset, j.digest, j.sequence)))
	return key, hex.EncodeToString(stamp[:]) + "\n" + string(j.payload)
}

const cachePausedScript = `
local old=redis.call('GET',KEYS[1])
if old and old~=ARGV[1] then return 0 end
if not old then redis.call('SET',KEYS[1],ARGV[1],'EX',300) end
return 1`

func (w *PausedWorker) cachePaused(ctx context.Context, key, value string, read bool) error {
	if read {
		got, err := w.cache.Do(ctx, "GET", key)
		if err != nil || got != value {
			return rbac.ErrUnavailable
		}
		return nil
	}
	ok, err := w.cache.Do(ctx, "EVAL", cachePausedScript, "1", key, value)
	if err != nil || ok != int64(1) {
		return rbac.ErrUnavailable
	}
	return nil
}
