package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/identity/rbac"
)

type uploadRuntime struct {
	*draftRegistry
	files *assets.FileStore
	slots chan struct{}
}

// NewSyntheticUploadHandler requires an exclusive private file root, never
// mounted by v1, a delivery worker or a static server. Caller owns its lifetime.
func NewSyntheticUploadHandler(iam, supply, demand *sql.DB, config []DraftTenant, credentials map[string]rbac.Session, private *assets.FileStore) (http.Handler, error) {
	reg, err := newDraftRegistry(iam, supply, demand, config, credentials)
	if err != nil || private == nil {
		return nil, rbac.ErrUnavailable
	}
	h := uploadRuntime{reg, private, make(chan struct{}, 4)}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /admin/v2/advertisers/{advertiser}/assets", h.handle)
	mux.HandleFunc("POST /admin/v2/advertisers/{advertiser}/assets/{asset}/verify", h.handle)
	return mux, nil
}

type uploadRequest struct {
	adv           rbac.ID
	key, id, data []byte
}

func (h uploadRuntime) handle(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || len(r.Header.Values("Authorization")) != 1 {
		draftFailure(w, rbac.ErrUnauthenticated)
		return
	}
	adv, err := uuidBytes(r.PathValue("advertiser"))
	if err != nil || r.URL.RawQuery != "" {
		draftFailure(w, rbac.ErrHidden)
		return
	}
	select {
	case h.slots <- struct{}{}:
		defer func() { <-h.slots }()
	default:
		w.WriteHeader(503)
		return
	}
	input := uploadRequest{adv: rbac.ID(adv)}
	if !input.parse(w, r) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var id string
	err = h.access.Upload(ctx, token, input.adv, func(ctx context.Context, tx *sql.Tx, p rbac.Principal) error {
		rt := h.tenants[p.Tenant]
		if !rt.allowed[input.adv] {
			return rbac.ErrHidden
		}
		var storeErr error
		id, storeErr = rt.store.upload(ctx, tx, p, h.files, input)
		return storeErr
	})
	if err != nil {
		uploadFailure(w, err)
		return
	}
	if input.id != nil {
		w.WriteHeader(204)
		return
	}
	writeJSON(w, 201, map[string]string{"id": id})
}

func (u *uploadRequest) parse(w http.ResponseWriter, r *http.Request) bool {
	var err error
	if id := r.PathValue("asset"); id != "" {
		u.id, err = uuidBytes(id)
		if err != nil || r.ContentLength != 0 {
			draftFailure(w, rbac.ErrHidden)
			return false
		}
		return true
	}
	u.key, err = uuidBytes(r.Header.Get("Idempotency-Key"))
	if err != nil || len(r.Header.Values("Idempotency-Key")) != 1 {
		w.WriteHeader(400)
		return false
	}
	// Never wait on an HTTP body while holding the demand epoch lock.
	if r.ContentLength < 1 || r.ContentLength > assets.MaxContentBytes {
		w.WriteHeader(413)
		return false
	}
	u.data, err = io.ReadAll(io.LimitReader(r.Body, r.ContentLength+1))
	if err != nil || int64(len(u.data)) != r.ContentLength {
		w.WriteHeader(400)
		return false
	}
	return true
}

func uploadFailure(w http.ResponseWriter, err error) {
	for _, bad := range []error{assets.ErrInvalidImage, assets.ErrDimensionsExceeded, assets.ErrUnsupportedMIME} {
		if errors.Is(err, bad) {
			w.WriteHeader(422)
			return
		}
	}
	draftFailure(w, err)
}

func (s *SQLStore) upload(ctx context.Context, tx *sql.Tx, p rbac.Principal, files *assets.FileStore, u uploadRequest) (string, error) {
	if rbac.ID(s.tenantID) != p.Tenant {
		return "", rbac.ErrHidden
	}
	var active int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM advertiser a JOIN tenant t ON t.tenant_id=a.tenant_id
 WHERE a.tenant_id=? AND a.advertiser_id=? AND a.status='active' AND t.status='active' FOR UPDATE`, s.tenantID, u.adv[:]).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) {
		return "", rbac.ErrHidden
	}
	if err != nil {
		return "", err
	}
	tenant := hex.EncodeToString(s.tenantID)
	query := "SELECT asset_id,asset_ref,digest FROM synthetic_upload_receipt WHERE tenant_id=? AND advertiser_id=?"
	args := []any{s.tenantID, u.adv[:]}
	if u.id != nil {
		query += " AND asset_id=?"
		args = append(args, u.id)
	} else {
		query += " AND actor_id=? AND request_key=?"
		args = append(args, p.Actor[:], u.key)
	}
	var id, digest []byte
	var ref string
	err = tx.QueryRowContext(ctx, query, args...).Scan(&id, &ref, &digest)
	sum := sha256.Sum256(u.data)
	if err == nil {
		if u.id == nil && !bytes.Equal(digest, sum[:]) {
			return "", errDraftConflict
		}
		return hex.EncodeToString(id), files.Verify(ctx, tenant, ref, hex.EncodeToString(digest))
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if u.id != nil {
		return "", rbac.ErrHidden
	}
	meta, err := files.Put(ctx, tenant, bytes.NewReader(u.data), hex.EncodeToString(sum[:]))
	if err != nil {
		return "", err
	}
	assetID, err := domain.NewUUIDv7()
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_upload_receipt
 (tenant_id,advertiser_id,actor_id,request_key,asset_id,epoch,asset_ref,digest,size_bytes,width_px,height_px,mime_type,created_at)
 VALUES (?,?,?,?,UNHEX(?),?,?,?,?,?,?,?,UTC_TIMESTAMP(6))`, s.tenantID, u.adv[:], p.Actor[:], u.key, assetID, p.Epoch, meta.AssetRef, sum[:], meta.SizeBytes, meta.Width, meta.Height, meta.MIMEType)
	return assetID, err
}
