//go:build targetinglive

package control

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
)

// Synthetic control-plane only. Draft divergence pauses preview. Never infer
// the targeting revision from a resource version or a tenant-wide clock.
type previewStamp struct {
	tg.Scope
	Version, Generation, Clock uint64
}

type approvedPreview struct {
	stamp  previewStamp
	digest [32]byte
	key    tg.Edition
	book   *decision.PreviewBook
}

const previewSQL = `SELECT l.version,l.targeting_version,p.config_version,c.manifest_version
FROM line_item l JOIN line_item_targeting_version v USING(tenant_id,line_item_id,targeting_version)
JOIN dsp_published_config p ON p.tenant_id=l.tenant_id AND p.aggregate_type='line_item'
AND p.aggregate_id=l.line_item_id AND p.aggregate_version=l.version
JOIN dsp_config_manifest_clock c ON c.tenant_id=l.tenant_id
WHERE l.tenant_id=? AND l.line_item_id=?`

func (s *SQLStore) previewStamp(ctx context.Context, id string) (previewStamp, error) {
	line, err := uuidBytes(id)
	if err != nil {
		return previewStamp{}, err
	}
	a := previewStamp{Scope: tg.Scope{Tenant: tg.ID(s.tenantID), Line: tg.ID(line)}}
	err = s.db.QueryRowContext(ctx, previewSQL, s.tenantID, line).Scan(&a.Version, &a.Revision, &a.Generation, &a.Clock)
	return a, err
}

// Accept one trusted offline rule for the entire single-line manifest. A
// restart must present the exact approved bytes. No fallback to an empty rule.
func (s *SQLStore) approvePreview(ctx context.Context, a previewStamp, raw []byte) (*approvedPreview, error) {
	if a.Tenant != tg.ID(s.tenantID) {
		return nil, tg.ErrPolicy
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer rollbackTx(tx)
	actual := previewStamp{Scope: tg.Scope{Tenant: a.Tenant, Line: a.Line}}
	err = tx.QueryRowContext(ctx, previewSQL+" FOR UPDATE", s.tenantID, a.Line[:]).Scan(&actual.Version, &actual.Revision, &actual.Generation, &actual.Clock)
	if err != nil || actual != a {
		return nil, tg.ErrPolicy
	}
	m, err := s.loadPublishedManifest(ctx, tx)
	if err != nil || m == nil || m.Version != fmt.Sprintf("%020d", a.Clock) {
		return nil, tg.ErrPolicy
	}
	line := hex.EncodeToString(a.Line[:])
	digest := sha256.Sum256(fmt.Appendf(nil, "preview/v1/%x/%s/%d/%d/%d/%d/%x", a.Tenant, line, a.Version, a.Revision, a.Generation, a.Clock, sha256.Sum256(raw)))
	m.Version = hex.EncodeToString(digest[:])
	key := tg.Edition{Tenant: a.Tenant, Manifest: m.Version}
	book, err := decision.CompilePreview(key, m, map[string]decision.ContextRule{line: {Scope: a.Scope, Raw: raw}}, []domain.WhiteListEntry{{Host: "ads.example.test", MIME: "image/png"}})
	if err != nil {
		return nil, err
	}
	p := &approvedPreview{a, digest, key, book}
	_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_preview_approval (tenant,line_id,generation,digest)
VALUES(?,?,?,?) ON DUPLICATE KEY UPDATE digest=digest`, s.tenantID, a.Line[:], a.Generation, digest[:])
	if err != nil {
		return nil, err
	}
	if !p.current(ctx, tx) {
		return nil, tg.ErrPolicy
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return p, nil
}

type previewReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (p *approvedPreview) current(ctx context.Context, r previewReader) bool {
	a := p.stamp
	var version, revision, generation, clock uint64
	err := r.QueryRowContext(ctx, previewSQL+` AND EXISTS (SELECT 1 FROM synthetic_preview_approval x
WHERE x.tenant=l.tenant_id AND x.line_id=l.line_item_id AND x.generation=p.config_version
AND x.digest=? AND x.withdrawn=FALSE)`, a.Tenant[:], a.Line[:], p.digest[:]).Scan(&version, &revision, &generation, &clock)
	return err == nil && version == a.Version && revision == a.Revision && generation == a.Generation && clock == a.Clock
}

func (s *SQLStore) previewCurrent(ctx context.Context, p *approvedPreview) bool {
	return p != nil && p.stamp.Tenant == tg.ID(s.tenantID) && p.current(ctx, s.db)
}

func (s *SQLStore) withdrawPreview(ctx context.Context, p *approvedPreview) error {
	if p == nil || p.stamp.Tenant != tg.ID(s.tenantID) {
		return tg.ErrPolicy
	}
	_, err := s.db.ExecContext(ctx, `UPDATE synthetic_preview_approval SET withdrawn=TRUE
WHERE tenant=? AND line_id=? AND generation=? AND digest=?`, s.tenantID, p.stamp.Line[:], p.stamp.Generation, p.digest[:])
	return err
}
