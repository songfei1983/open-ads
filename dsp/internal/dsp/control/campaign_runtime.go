package control

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
)

// DraftTenant is trusted provisioning input, never decoded from HTTP.
// IDs match the pre-provisioned advertiser organizations in identity.
type DraftTenant struct {
	Tenant      rbac.ID
	Advertisers []rbac.ID
}

type draftRuntime struct {
	store   *SQLStore
	allowed map[rbac.ID]bool
}

type draftRegistry struct {
	access  *rbac.CampaignAccess
	tenants map[rbac.ID]draftRuntime
}

// NewSyntheticCampaignHandler builds a closed, bounded set of tenant stores.
// Mount only on an isolated listener with dedicated synthetic databases.
// No v1 fallback, publisher, outbox worker or global tenant switch is installed.
func NewSyntheticCampaignHandler(identity, supply, demand *sql.DB, config []DraftTenant, credentials map[string]rbac.Session) (http.Handler, error) {
	reg, err := newDraftRegistry(identity, supply, demand, config, credentials)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /admin/v2/advertisers/{advertiser}/campaigns", reg.serve)
	mux.HandleFunc("GET /admin/v2/advertisers/{advertiser}/campaigns/{campaign}", reg.serve)
	return mux, nil
}

func newDraftRegistry(identity, supply, demand *sql.DB, config []DraftTenant, credentials map[string]rbac.Session) (*draftRegistry, error) {
	fence, err := rbac.NewFence(identity, supply, demand)
	if err != nil {
		return nil, err
	}
	access, err := fence.NewCampaignAccess(credentials)
	if err != nil {
		return nil, err
	}
	if len(config) == 0 || len(config) > 32 {
		return nil, rbac.ErrUnavailable
	}
	reg := draftRegistry{access, make(map[rbac.ID]draftRuntime, len(config))}
	for _, entry := range config {
		if err := reg.add(demand, entry); err != nil {
			return nil, err
		}
	}
	return &reg, nil
}

func (reg draftRegistry) add(db *sql.DB, c DraftTenant) error {
	if c.Tenant == (rbac.ID{}) || reg.tenants[c.Tenant].store != nil || len(c.Advertisers) == 0 || len(c.Advertisers) > 128 {
		return rbac.ErrUnavailable
	}
	store, err := NewSQLStore(db, hex.EncodeToString(c.Tenant[:]))
	if err != nil {
		return err
	}
	allowed := make(map[rbac.ID]bool, len(c.Advertisers))
	for _, id := range c.Advertisers {
		if id == (rbac.ID{}) || allowed[id] {
			return rbac.ErrUnavailable
		}
		allowed[id] = true
	}
	reg.tenants[c.Tenant] = draftRuntime{store, allowed}
	return nil
}

type draftInput struct {
	StartsAt time.Time  `json:"starts_at"`
	EndsAt   *time.Time `json:"ends_at,omitempty"`
}

type draftRequestData struct {
	advertiser rbac.ID
	id, key    []byte
	item       Campaign
}

func (reg draftRegistry) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(r.Header.Values("Authorization")) != 1 {
		draftFailure(w, rbac.ErrUnauthenticated)
		return
	}
	advertiser, err := uuidBytes(r.PathValue("advertiser"))
	if err != nil || r.URL.RawQuery != "" {
		draftFailure(w, rbac.ErrHidden)
		return
	}
	data := draftRequestData{advertiser: rbac.ID(advertiser)}
	action, status := "order.read", http.StatusOK
	if r.Method == http.MethodPost {
		action, status = "order.create", http.StatusCreated
		if !data.parse(w, r) {
			return
		}
	} else {
		data.id, err = uuidBytes(r.PathValue("campaign"))
		if err != nil {
			draftFailure(w, rbac.ErrHidden)
			return
		}
	}
	var result Campaign
	err = reg.access.Do(r.Context(), token, data.advertiser, action, func(ctx context.Context, tx *sql.Tx, p rbac.Principal) error {
		rt := reg.tenants[p.Tenant]
		if !rt.allowed[data.advertiser] {
			return rbac.ErrHidden
		}
		var storeErr error
		result, storeErr = rt.store.draft(ctx, tx, p, data)
		return storeErr
	})
	if err != nil {
		draftFailure(w, err)
		return
	}
	writeJSON(w, status, result)
}

func (d *draftRequestData) parse(w http.ResponseWriter, r *http.Request) bool {
	var input draftInput
	if !decodeBody(w, r, &input) {
		return false
	}
	d.item = Campaign{AdvertiserID: r.PathValue("advertiser"), Status: "paused", StartsAt: input.StartsAt, EndsAt: input.EndsAt}
	key, err := uuidBytes(r.Header.Get("Idempotency-Key"))
	if err != nil || len(r.Header.Values("Idempotency-Key")) != 1 || d.item.Validate() != nil || input.StartsAt.Nanosecond()%1000 != 0 || input.EndsAt != nil && input.EndsAt.Nanosecond()%1000 != 0 {
		writeAPIError(w, 400, "invalid_request", "invalid draft or request key")
		return false
	}
	d.key = key
	return true
}

var errDraftConflict = errors.New("draft replay conflict")

func draftFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, rbac.ErrUnauthenticated):
		writeAPIError(w, 401, "unauthenticated", "authentication required")
	case errors.Is(err, rbac.ErrHidden):
		writeAPIError(w, 404, "not_found", "not found")
	case errors.Is(err, errDraftConflict):
		writeAPIError(w, 409, "conflict", "request key already used")
	case errors.Is(err, rbac.ErrCommitUnknown):
		writeAPIError(w, 503, "commit_unknown", "retry with the same key")
	default:
		writeAPIError(w, 503, "unavailable", "service unavailable")
	}
}

func (s *SQLStore) draft(ctx context.Context, tx *sql.Tx, p rbac.Principal, d draftRequestData) (Campaign, error) {
	if rbac.ID(s.tenantID) != p.Tenant {
		return Campaign{}, rbac.ErrHidden
	}
	var active int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM advertiser a JOIN tenant t ON t.tenant_id=a.tenant_id
 WHERE a.tenant_id=? AND a.advertiser_id=? AND a.status='active' AND t.status='active' FOR UPDATE`, s.tenantID, d.advertiser[:]).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return Campaign{}, rbac.ErrHidden
	}
	if err != nil {
		return Campaign{}, err
	}
	existing, err := s.lookupDraft(ctx, tx, p, d)
	if !errors.Is(err, sql.ErrNoRows) {
		return existing, err
	}
	if d.key == nil {
		return Campaign{}, rbac.ErrHidden
	}
	created, err := s.insertCampaign(ctx, tx, d.item)
	if err != nil {
		return Campaign{}, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_campaign_receipt
 (tenant_id,advertiser_id,actor_id,request_key,campaign_id,epoch,created_at)
 VALUES (?,?,?,?,UNHEX(?),?,UTC_TIMESTAMP(6))`, s.tenantID, d.advertiser[:], p.Actor[:], d.key, created.ID, p.Epoch)
	return created, err
}

func (s *SQLStore) lookupDraft(ctx context.Context, tx *sql.Tx, p rbac.Principal, d draftRequestData) (Campaign, error) {
	query := `SELECT c.campaign_id,c.starts_at,c.ends_at FROM synthetic_campaign_receipt r
 JOIN campaign c ON c.tenant_id=r.tenant_id AND c.advertiser_id=r.advertiser_id AND c.campaign_id=r.campaign_id
 WHERE r.tenant_id=? AND r.advertiser_id=? AND c.version=1 AND c.status='paused'`
	args := []any{s.tenantID, d.advertiser[:]}
	if d.key != nil {
		query += " AND r.actor_id=? AND r.request_key=?"
		args = append(args, p.Actor[:], d.key)
	} else {
		query += " AND r.campaign_id=?"
		args = append(args, d.id)
	}
	var id []byte
	item := Campaign{AdvertiserID: hex.EncodeToString(d.advertiser[:]), Status: "paused", Version: 1, PublishStatus: "draft"}
	if err := tx.QueryRowContext(ctx, query, args...).Scan(&id, &item.StartsAt, &item.EndsAt); err != nil {
		return Campaign{}, err
	}
	item.ID = hex.EncodeToString(id)
	if d.key != nil && (!item.StartsAt.Equal(d.item.StartsAt) || !sameEnd(item.EndsAt, d.item.EndsAt)) {
		return Campaign{}, errDraftConflict
	}
	return item, nil
}

func sameEnd(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Equal(*b)
}
