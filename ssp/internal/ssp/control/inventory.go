package control

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"github.com/songfei1983/open-ads/identity/rbac"
)

// NewSyntheticInventoryHandler serves only publisher-owned placement reads and
// publication. The tenant stores are fixed at construction. No v1 fallback or
// delivery worker belongs on this isolated listener.
func NewSyntheticInventoryHandler(identity, supply, demand *sql.DB, tenants []rbac.ID, credentials map[string]rbac.Session) (http.Handler, error) {
	if len(tenants) == 0 || len(tenants) > 32 {
		return nil, rbac.ErrUnavailable
	}
	fence, err := rbac.NewFence(identity, supply, demand)
	if err != nil {
		return nil, err
	}
	access, err := fence.NewCampaignAccess(credentials)
	if err != nil {
		return nil, err
	}
	stores := make(map[rbac.ID]*SQLStore, len(tenants))
	for _, tenant := range tenants {
		if tenant == (rbac.ID{}) || stores[tenant] != nil {
			return nil, rbac.ErrUnavailable
		}
		store, err := NewSQLStore(supply, hex.EncodeToString(tenant[:]))
		if err != nil {
			return nil, err
		}
		stores[tenant] = store
	}
	mux := http.NewServeMux()
	const path = "/admin/v2/publishers/{publisher}/placements/{placement}"
	h := inventoryHandler{stores, access}
	mux.HandleFunc("GET "+path, h.serve)
	mux.HandleFunc("POST "+path+"/publish", h.serve)
	return mux, nil
}

type inventoryHandler struct {
	stores map[rbac.ID]*SQLStore
	access *rbac.CampaignAccess
}

type inventoryItem struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	Version   uint64 `json:"version"`
	Published uint64 `json:"published_version"`
}

func (h inventoryHandler) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(r.Header.Values("Authorization")) != 1 {
		inventoryFailure(w, rbac.ErrUnauthenticated)
		return
	}
	publisher, err := decodeID(r.PathValue("publisher"))
	placement, parseErr := decodeID(r.PathValue("placement"))
	if err != nil || parseErr != nil || r.URL.RawQuery != "" {
		inventoryFailure(w, ErrNotFound)
		return
	}
	action, status := "inventory.read", 200
	var input struct {
		Version uint64 `json:"version"`
	}
	if r.Method == http.MethodPost {
		if !decodeBody(w, r, &input) {
			return
		}
		if input.Version == 0 {
			writeAPIError(w, 400, CodeInvalidRequest, "version required")
			return
		}
		action, status = "inventory.publish", 202
	}
	var response any
	err = h.access.Inventory(r.Context(), token, rbac.ID(publisher), action, func(ctx context.Context, tx *sql.Tx, p rbac.Principal) error {
		store := h.stores[p.Tenant]
		if store == nil {
			return ErrNotFound
		}
		var err error
		response, err = store.inventory(ctx, tx, p, placement, input.Version)
		return err
	})
	if err != nil {
		inventoryFailure(w, err)
		return
	}
	writeJSON(w, status, response)
}

func inventoryFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, rbac.ErrUnauthenticated):
		writeAPIError(w, 401, "unauthenticated", "authentication required")
	case errors.Is(err, rbac.ErrHidden), errors.Is(err, ErrNotFound), errors.Is(err, sql.ErrNoRows):
		writeAPIError(w, 404, CodeNotFound, "not found")
	case errors.Is(err, ErrVersionConflict):
		writeAPIError(w, 409, "conflict", "stale version")
	case errors.Is(err, ErrInvalidReference):
		writeAPIError(w, 422, CodeBusinessRule, "parent not published")
	case errors.Is(err, rbac.ErrCommitUnknown):
		writeAPIError(w, 503, "commit_unknown", "retry identical version")
	default:
		writeAPIError(w, 503, "unavailable", "service unavailable")
	}
}

// Lock the full ownership chain. Unpublished parent changes cannot silently
// move a slot between publishers while a different owner is still projected.
func (s *SQLStore) inventory(ctx context.Context, tx *sql.Tx, p rbac.Principal, id []byte, version uint64) (any, error) {
	if rbac.ID(s.tenantID) != p.Tenant {
		return nil, ErrNotFound
	}
	item := inventoryItem{ID: hex.EncodeToString(id)}
	err := tx.QueryRowContext(ctx, `SELECT x.name,x.status,x.version,x.published_version
 FROM placement x JOIN property site ON site.tenant_id=x.tenant_id AND site.property_id=x.property_id
 JOIN publisher pub ON pub.tenant_id=site.tenant_id AND pub.publisher_id=site.publisher_id
 JOIN tenant t ON t.tenant_id=x.tenant_id
 WHERE x.tenant_id=? AND x.placement_id=? AND pub.publisher_id=? AND t.status='active'
 AND pub.status='active' AND site.status='active' AND pub.published_version=pub.version
 AND site.published_version=site.version FOR UPDATE`, s.tenantID, id, p.Organization[:]).Scan(&item.Name, &item.Status, &item.Version, &item.Published)
	if err != nil {
		return nil, err
	}
	if version == 0 {
		return item, nil
	}
	config, err := s.publishInventory(ctx, tx, p, id, version, item.Version)
	if err != nil {
		return nil, err
	}
	return map[string]string{"id": item.ID, "config_version": config, "publish_status": "pending"}, nil
}

func (s *SQLStore) publishInventory(ctx context.Context, tx *sql.Tx, p rbac.Principal, id []byte, expected, current uint64) (string, error) {
	var config string
	err := tx.QueryRowContext(ctx, `SELECT config_version FROM synthetic_placement_publish
 WHERE tenant_id=? AND publisher_id=? AND placement_id=? AND expected_version=? AND actor_id=?`,
		s.tenantID, p.Organization[:], id, expected, p.Actor[:]).Scan(&config)
	if err == nil {
		return config, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if current != expected {
		return "", ErrVersionConflict
	}
	spec, _ := specFor(AggregatePlacement)
	config, err = s.publishTx(ctx, tx, spec, AggregatePlacement, id, expected)
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_placement_publish
 (tenant_id,publisher_id,placement_id,expected_version,actor_id,epoch,config_version,created_at)
 VALUES (?,?,?,?,?,?,?,UTC_TIMESTAMP(6))`, s.tenantID, p.Organization[:], id, expected, p.Actor[:], p.Epoch, config)
	return config, err
}
