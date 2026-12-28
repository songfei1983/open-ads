package control

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/google/uuid"
	"github.com/songfei1983/open-ads/identity/rbac"
)

// NewSyntheticSegmentHandler is isolated from all production and v1 muxes.
func NewSyntheticSegmentHandler(iam *sql.DB, conn clickhouse.Conn, tenants []rbac.ID, credentials map[string]rbac.Session) (http.Handler, error) {
	access, err := rbac.NewSyntheticSegmentReader(iam, credentials)
	if err != nil || conn == nil || len(tenants) == 0 || len(tenants) > 32 {
		return nil, rbac.ErrUnavailable
	}
	stores := make(map[rbac.ID]*ClickHouseStore, len(tenants))
	for _, id := range tenants {
		if id == (rbac.ID{}) || stores[id] != nil {
			return nil, rbac.ErrUnavailable
		}
		stores[id] = NewClickHouseStore(conn, uuid.UUID(id))
	}
	return segmentHandler(access.Version, stores), nil
}

type versionCheck func(context.Context, string, func(context.Context, rbac.ID) (uint64, error)) (uint64, error)

func segmentHandler(check versionCheck, stores map[rbac.ID]*ClickHouseStore) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		id, found := strings.CutPrefix(r.URL.Path, "/admin/v2/segments/")
		id, valid := strings.CutSuffix(id, "/version")
		if r.Method != "GET" || !found || !valid || !idPattern.MatchString(id) || r.URL.RawQuery != "" || r.URL.RawPath != "" {
			w.WriteHeader(404)
			return
		}
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(r.Header.Values("Authorization")) != 1 {
			w.WriteHeader(401)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		v, err := check(ctx, token, func(ctx context.Context, tenant rbac.ID) (uint64, error) {
			store := stores[tenant]
			if store == nil || store.TenantID() != uuid.UUID(tenant) {
				return 0, rbac.ErrHidden
			}
			return store.segmentVersion(ctx, id)
		})
		switch {
		case errors.Is(err, rbac.ErrHidden):
			w.WriteHeader(404)
		case errors.Is(err, rbac.ErrUnauthenticated):
			w.WriteHeader(401)
		case err != nil:
			w.WriteHeader(503)
		default:
			w.Header().Set("Content-Type", "application/json")
			if err := json.NewEncoder(w).Encode(struct {
				Version uint64 `json:"version"`
			}{v}); err != nil {
				return
			}
		}
	})
}

func (s *ClickHouseStore) segmentVersion(ctx context.Context, id string) (uint64, error) {
	var version uint64
	err := s.conn.QueryRow(ctx, `SELECT version FROM dmp_segment_definition_version
 WHERE tenant_id=? AND segment_id=? ORDER BY version DESC, revision_id ASC LIMIT 1
 SETTINGS use_query_cache=0, max_execution_time=1,max_rows_to_read=100000,max_bytes_to_read=16777216,read_overflow_mode='throw'`, s.tenantID, id).Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, rbac.ErrHidden
	}
	if err != nil {
		return 0, rbac.ErrUnavailable
	}
	return version, nil
}
