package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/identity/rbac"
)

// NewSyntheticPublicationHandler is for isolated, paused campaigns only.
// The approved asset is evidence, never a public URL or an active creative.
func NewSyntheticPublicationHandler(iam, supply, demand *sql.DB, config []DraftTenant, credentials map[string]rbac.Session, private *assets.FileStore) (http.Handler, error) {
	reg, err := newDraftRegistry(iam, supply, demand, config, credentials)
	if err != nil || private == nil {
		return nil, rbac.ErrUnavailable
	}
	h := publicationRuntime{reg, private}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /admin/v2/advertisers/{advertiser}/campaigns/{campaign}/assets/{asset}/{operation}", h.handle)
	return mux, nil
}

type publicationRuntime struct {
	*draftRegistry
	files *assets.FileStore
}
type publication struct {
	adv                          rbac.ID
	campaign, asset, key, digest []byte
	version                      uint64
	operation                    string
}

func (u *publication) parse(r *http.Request) string {
	adv, e := uuidBytes(r.PathValue("advertiser"))
	campaign, f := uuidBytes(r.PathValue("campaign"))
	asset, g := uuidBytes(r.PathValue("asset"))
	if e != nil || f != nil || g != nil || r.ContentLength != 0 || r.URL.RawQuery != "" {
		return ""
	}
	u.adv, u.campaign, u.asset, u.operation = rbac.ID(adv), campaign, asset, r.PathValue("operation")
	match := r.Header.Get("If-Match")
	v, err := strconv.ParseUint(strings.Trim(match, `"`), 10, 64)
	if err != nil || v == 0 || match != strconv.Quote(strconv.FormatUint(v, 10)) || len(r.Header.Values("If-Match")) != 1 {
		return ""
	}
	u.version = v
	return u.action(r.Header)
}

func (u *publication) action(header http.Header) string {
	switch u.operation {
	case "approved", "rejected":
		digest, err := hex.DecodeString(header.Get("X-Asset-SHA256"))
		if err != nil || len(digest) != 32 || len(header.Values("X-Asset-SHA256")) != 1 {
			return ""
		}
		u.digest = digest
		return "creative.review"
	case "publish", "receipt":
		key, err := uuidBytes(header.Get("Idempotency-Key"))
		if err != nil || len(header.Values("Idempotency-Key")) != 1 {
			return ""
		}
		u.key = key
		return "campaign.publish"
	}
	return ""
}

func (h publicationRuntime) handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(r.Header.Values("Authorization")) != 1 {
		draftFailure(w, rbac.ErrUnauthenticated)
		return
	}
	var u publication
	action := u.parse(r)
	if action == "" {
		w.WriteHeader(400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var event string
	err := h.access.Publication(ctx, token, u.adv, action, func(ctx context.Context, tx *sql.Tx, p rbac.Principal) error {
		rt := h.tenants[p.Tenant]
		if !rt.allowed[u.adv] {
			return rbac.ErrHidden
		}
		var err error
		event, err = rt.store.publishScoped(ctx, tx, p, h.files, u)
		return err
	})
	if errors.Is(err, errDraftConflict) {
		writeAPIError(w, 409, "conflict", "version, decision or request conflict")
		return
	}
	if err != nil {
		draftFailure(w, err)
		return
	}
	if event == "" {
		w.WriteHeader(204)
		return
	}
	status := 202
	if u.operation == "receipt" {
		status = 200
	}
	writeJSON(w, status, map[string]string{"event_id": event, "status": "recorded"})
}

func (s *SQLStore) publishScoped(ctx context.Context, tx *sql.Tx, p rbac.Principal, files *assets.FileStore, u publication) (string, error) {
	if rbac.ID(s.tenantID) != p.Tenant {
		return "", rbac.ErrHidden
	}
	var version uint64
	var creator, uploader, digest []byte
	var ref string
	err := tx.QueryRowContext(ctx, `SELECT c.version,d.actor_id,u.actor_id,u.asset_ref,u.digest FROM campaign c
 JOIN tenant t ON t.tenant_id=c.tenant_id AND t.status='active'
 JOIN advertiser a ON a.tenant_id=c.tenant_id AND a.advertiser_id=c.advertiser_id AND a.status='active'
 JOIN synthetic_campaign_receipt d ON d.tenant_id=c.tenant_id AND d.campaign_id=c.campaign_id AND d.advertiser_id=c.advertiser_id
 JOIN synthetic_upload_receipt u ON u.tenant_id=c.tenant_id AND u.advertiser_id=c.advertiser_id
 WHERE c.tenant_id=? AND c.advertiser_id=? AND c.campaign_id=? AND u.asset_id=? AND c.status='paused' FOR UPDATE`,
		s.tenantID, u.adv[:], u.campaign, u.asset).Scan(&version, &creator, &uploader, &ref, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		return "", rbac.ErrHidden
	}
	if err != nil {
		return "", err
	}
	if u.key != nil {
		event, err := u.receipt(ctx, tx, p)
		if err != nil || event != "" {
			return event, err
		}
	}
	if version != u.version {
		return "", errDraftConflict
	}
	if err := files.Verify(ctx, hex.EncodeToString(s.tenantID), ref, hex.EncodeToString(digest)); err != nil {
		return "", err
	}
	if !u.independent(p, creator, uploader, digest) {
		return "", rbac.ErrHidden
	}
	if err := u.review(ctx, tx, p, digest); err != nil || u.key == nil {
		return "", err
	}
	if err := validateCampaignPublish(ctx, tx, s.tenantID, u.campaign); err != nil {
		return "", err
	}
	event, err := s.publishProjection(ctx, tx, "campaign", u.campaign, u.version)
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_publish_receipt
 (tenant_id,advertiser_id,campaign_id,version,asset_id,actor_id,epoch,request_key,event_id,created_at)
 VALUES(?,?,?,?,?,?,?,?,UNHEX(?),UTC_TIMESTAMP(6))`, s.tenantID, u.adv[:], u.campaign, u.version, u.asset, p.Actor[:], p.Epoch, u.key, event)
	return event, err
}

func (u publication) independent(p rbac.Principal, creator, uploader, digest []byte) bool {
	return u.key != nil || (!bytes.Equal(p.Actor[:], creator) && !bytes.Equal(p.Actor[:], uploader) && bytes.Equal(u.digest, digest))
}

// publishScoped already locks the advertiser and campaign before the first
// consistent read. Both receipts and decisions are append-only. Locking
// missing rows here would gap-lock other tenants' first inserts.
func (u publication) receipt(ctx context.Context, tx *sql.Tx, p rbac.Principal) (string, error) {
	var event []byte
	var same int
	err := tx.QueryRowContext(ctx, `SELECT event_id,campaign_id=? AND version=? AND asset_id=? AND actor_id=? AND request_key=?
 FROM synthetic_publish_receipt WHERE tenant_id=? AND advertiser_id=? AND
 ((actor_id=? AND request_key=?) OR (campaign_id=? AND version=?))`,
		u.campaign, u.version, u.asset, p.Actor[:], u.key, p.Tenant[:], u.adv[:], p.Actor[:], u.key, u.campaign, u.version).Scan(&event, &same)
	if errors.Is(err, sql.ErrNoRows) {
		if u.operation == "receipt" {
			return "", rbac.ErrHidden
		}
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if same != 1 {
		return "", errDraftConflict
	}
	return hex.EncodeToString(event), nil
}

func (u publication) review(ctx context.Context, tx *sql.Tx, p rbac.Principal, digest []byte) error {
	var reviewer, asset, hash []byte
	var decision string
	err := tx.QueryRowContext(ctx, `SELECT reviewer_id,asset_id,digest,decision FROM synthetic_campaign_review
 WHERE tenant_id=? AND advertiser_id=? AND campaign_id=? AND version=? AND epoch=?`,
		p.Tenant[:], u.adv[:], u.campaign, u.version, p.Epoch).Scan(&reviewer, &asset, &hash, &decision)
	if errors.Is(err, sql.ErrNoRows) {
		if u.key != nil {
			return rbac.ErrHidden
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_campaign_review
 (tenant_id,advertiser_id,campaign_id,version,asset_id,digest,reviewer_id,epoch,decision,reviewed_at)
 VALUES(?,?,?,?,?,?,?,?,?,UTC_TIMESTAMP(6))`, p.Tenant[:], u.adv[:], u.campaign, u.version, u.asset, digest, p.Actor[:], p.Epoch, u.operation)
		return err
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(asset, u.asset) || !bytes.Equal(hash, digest) {
		return rbac.ErrHidden
	}
	if u.key == nil {
		if !bytes.Equal(reviewer, p.Actor[:]) || decision != u.operation {
			return errDraftConflict
		}
		return nil
	}
	if decision != "approved" || bytes.Equal(reviewer, p.Actor[:]) {
		return rbac.ErrHidden
	}
	return nil
}
