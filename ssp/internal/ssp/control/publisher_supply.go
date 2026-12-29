//go:build inventorylive

package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
	adapter "github.com/songfei1983/open-ads/ssp/internal/ssp/adapter/http"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
)

// NewPublisherSupply mounts only signed inventory validation. A human publisher
// grant and an independently published supply key are both mandatory.
func NewPublisherSupply(identity, supply, demand *sql.DB, credentials map[string]rbac.Session, logger *slog.Logger) (http.Handler, error) {
	if logger == nil || len(credentials) == 0 || len(credentials) > 32 {
		return nil, rbac.ErrUnavailable
	}
	f, err := rbac.NewFence(identity, supply, demand)
	if err != nil {
		return nil, err
	}
	access, err := f.NewCampaignAccess(credentials)
	if err != nil {
		return nil, err
	}
	owners := map[string]rbac.ID{}
	servers := map[rbac.ID]*adapter.Server{}
	for token, session := range credentials {
		p := session.Subject
		if p.Kind != "publisher" || p.Service {
			return nil, rbac.ErrHidden
		}
		owners[snapshot.HashSHA256Hex(token)] = p.Organization
		if servers[p.Tenant] == nil {
			servers[p.Tenant] = adapter.NewServer(&config.Config{RequireSupplySignature: true, RequestSignatureTTL: time.Minute, AuctionTimeout: 25 * time.Millisecond}, logger)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /openrtb2/auction", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token, key, ok := supplyCredentials(r)
		if !ok {
			inventoryFailure(w, rbac.ErrUnauthenticated)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		var projection *snapshot.Manifest
		var server *adapter.Server
		err = access.Inventory(r.Context(), token, owners[snapshot.HashSHA256Hex(token)], "inventory.read", func(ctx context.Context, tx *sql.Tx, p rbac.Principal) error {
			store, err := NewSQLStore(supply, hex.EncodeToString(p.Tenant[:]))
			if err != nil {
				return err
			}
			server = servers[p.Tenant]
			projection, err = store.publisherProjection(ctx, tx, p, key)
			return err
		})
		if err != nil {
			inventoryFailure(w, err)
			return
		}
		server.PublishedSupply(w, r, projection)
	})
	return mux, nil
}

func (s *SQLStore) publisherProjection(ctx context.Context, tx *sql.Tx, p rbac.Principal, key string) (*snapshot.Manifest, error) {
	var version uint64
	err := tx.QueryRowContext(ctx, `SELECT m.manifest_version FROM ssp_config_manifest m JOIN tenant t ON t.tenant_id=m.tenant_id WHERE m.tenant_id=? AND t.status='active' LOCK IN SHARE MODE`, p.Tenant[:]).Scan(&version)
	if err != nil {
		return nil, err
	}
	var pending bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM ssp_config_outbox WHERE tenant_id=? AND published_at IS NULL)", p.Tenant[:]).Scan(&pending); err != nil || pending {
		return nil, rbac.ErrUnavailable
	}
	m, err := s.loadPublishedManifest(ctx, tx, snapshot.FormatVersion(version))
	if err != nil {
		return nil, err
	}
	hash := snapshot.HashSHA256Hex(key)
	matches := 0
	for _, endpoint := range m.SupplyEndpoints {
		if endpoint.CredentialSHA256 == hash {
			matches++
		}
	}
	ep, ok := m.SupplyByCredentialHash(hash)
	if !ok || matches != 1 || m.Properties[ep.PropertyID].PublisherID != hex.EncodeToString(p.Organization[:]) {
		return nil, rbac.ErrHidden
	}
	// Do not expose active slot existence outside the credential's property.
	for id, slot := range m.Placements {
		if slot.PropertyID != ep.PropertyID {
			delete(m.Placements, id)
		}
	}
	return m, nil
}

func supplyCredentials(r *http.Request) (string, string, bool) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	key := r.Header.Get("X-Supply-Key")
	if !ok || len(r.Header.Values("Authorization")) != 1 || len(r.Header.Values("X-Supply-Key")) != 1 || key == "" || key != strings.TrimSpace(key) || r.URL.RawQuery != "" {
		return "", "", false
	}
	return token, key, true
}
