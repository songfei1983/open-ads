//go:build targetinglive

package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"slices"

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

type previewRule struct {
	stamp previewStamp
	raw   []byte
}
type sealedLine struct {
	stamp  previewStamp
	digest [32]byte
}
type approvedPreview struct {
	lines []sealedLine
	key   tg.Edition
	book  *decision.PreviewBook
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

func previewWhitelist() []domain.WhiteListEntry {
	return []domain.WhiteListEntry{{Host: "ads.example.test", MIME: "image/png"}}
}

func (s *SQLStore) approvePreview(ctx context.Context, a previewStamp, raw []byte) (*approvedPreview, error) {
	return s.approveSlate(ctx, []previewRule{{a, raw}})
}

// Lock in line order. The line seal survives unrelated publications; the
// edition includes the entire ordered seal vector and tenant clock.
func (s *SQLStore) approveSlate(ctx context.Context, input []previewRule) (*approvedPreview, error) {
	if len(input) == 0 || len(input) > 10000 {
		return nil, tg.ErrPolicy
	}
	ordered := slices.Clone(input)
	slices.SortFunc(ordered, func(a, b previewRule) int { return bytes.Compare(a.stamp.Line[:], b.stamp.Line[:]) })
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer rollbackTx(tx)
	clock := ordered[0].stamp.Clock
	rules := make(map[string]decision.ContextRule, len(input))
	hash := sha256.New()
	hash.Write(fmt.Appendf(nil, "slate/v1/%x/%d/", s.tenantID, clock))
	p := &approvedPreview{}
	for _, r := range ordered {
		id := hex.EncodeToString(r.stamp.Line[:])
		if _, dup := rules[id]; dup || r.stamp.Clock != clock {
			return nil, tg.ErrPolicy
		}
		seal, e := s.sealPreview(ctx, tx, r)
		if e != nil {
			return nil, e
		}
		rules[id] = decision.ContextRule{Scope: r.stamp.Scope, Raw: r.raw}
		p.lines = append(p.lines, seal)
		hash.Write(seal.digest[:])
	}
	m, err := s.loadPublishedManifest(ctx, tx)
	if err != nil || m == nil || m.Version != fmt.Sprintf("%020d", clock) {
		return nil, tg.ErrPolicy
	}
	m.Version = hex.EncodeToString(hash.Sum(nil))
	p.key = tg.Edition{Tenant: tg.ID(s.tenantID), Manifest: m.Version}
	p.book, err = decision.CompilePreview(p.key, m, rules, previewWhitelist())
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return p, nil
}

func (s *SQLStore) sealPreview(ctx context.Context, tx *sql.Tx, r previewRule) (sealedLine, error) {
	a := r.stamp
	if a.Tenant != tg.ID(s.tenantID) || len(r.raw) > 16384 {
		return sealedLine{}, tg.ErrPolicy
	}
	actual := previewStamp{Scope: tg.Scope{Tenant: a.Tenant, Line: a.Line}}
	err := tx.QueryRowContext(ctx, previewSQL+" FOR UPDATE", s.tenantID, a.Line[:]).Scan(&actual.Version, &actual.Revision, &actual.Generation, &actual.Clock)
	if err != nil || actual != a {
		return sealedLine{}, tg.ErrPolicy
	}
	digest := sha256.Sum256(fmt.Appendf(nil, "line/v2/%x/%x/%d/%d/%d/%x", a.Tenant, a.Line, a.Version, a.Revision, a.Generation, sha256.Sum256(r.raw)))
	_, err = tx.ExecContext(ctx, `INSERT INTO synthetic_preview_approval (tenant,line_id,generation,digest)
VALUES(?,?,?,?) ON DUPLICATE KEY UPDATE digest=digest`, s.tenantID, a.Line[:], a.Generation, digest[:])
	if err != nil {
		return sealedLine{}, err
	}
	var ok bool
	err = tx.QueryRowContext(ctx, `SELECT digest=? AND withdrawn=FALSE FROM synthetic_preview_approval
WHERE tenant=? AND line_id=? AND generation=? FOR UPDATE`, digest[:], s.tenantID, a.Line[:], a.Generation).Scan(&ok)
	if err != nil || !ok {
		return sealedLine{}, tg.ErrPolicy
	}
	return sealedLine{a, digest}, nil
}

// One consistent control-plane read, independent of candidate count.
func (s *SQLStore) previewCurrent(ctx context.Context, p *approvedPreview) (valid bool) {
	if p == nil || p.key.Tenant != tg.ID(s.tenantID) || len(p.lines) == 0 {
		return false
	}
	return s.matchPreview(ctx, p, nil)
}

func (s *SQLStore) matchPreview(ctx context.Context, p *approvedPreview, tx *sql.Tx) (valid bool) {
	const query = `SELECT l.line_item_id,l.version,l.targeting_version,p.config_version,c.manifest_version,x.digest
FROM line_item l JOIN line_item_targeting_version v USING(tenant_id,line_item_id,targeting_version)
JOIN dsp_published_config p ON p.tenant_id=l.tenant_id AND p.aggregate_type='line_item'
AND p.aggregate_id=l.line_item_id AND p.aggregate_version=l.version
JOIN dsp_config_manifest_clock c ON c.tenant_id=l.tenant_id
JOIN synthetic_preview_approval x ON x.tenant=l.tenant_id AND x.line_id=l.line_item_id AND x.generation=p.config_version
WHERE l.tenant_id=? AND x.withdrawn=FALSE`
	const order = " ORDER BY l.line_item_id"
	var rows *sql.Rows
	var err error
	if tx != nil {
		rows, err = tx.QueryContext(ctx, query+order+" FOR UPDATE", s.tenantID)
	} else {
		rows, err = s.db.QueryContext(ctx, query+` AND EXISTS(SELECT 1 FROM synthetic_preview_rollout g
 WHERE g.tenant=l.tenant_id AND g.manifest_clock=c.manifest_version AND g.edition=UNHEX(?) AND g.capability=? AND NOT g.paused)`+order, s.tenantID, p.key.Manifest, coarseV1)
	}
	if err != nil {
		return false
	}
	defer func() {
		if rows.Close() != nil {
			valid = false
		}
	}()
	i := 0
	for rows.Next() {
		var id, digest []byte
		a := previewStamp{}
		if i >= len(p.lines) || rows.Scan(&id, &a.Version, &a.Revision, &a.Generation, &a.Clock, &digest) != nil {
			return false
		}
		want := p.lines[i]
		a.Tenant = p.key.Tenant
		a.Line = want.stamp.Line
		if a != want.stamp || !bytes.Equal(id, a.Line[:]) || !bytes.Equal(digest, want.digest[:]) {
			return false
		}
		i++
	}
	return rows.Err() == nil && i == len(p.lines)
}

func (s *SQLStore) withdrawPreview(ctx context.Context, p *approvedPreview) error {
	if p == nil || p.key.Tenant != tg.ID(s.tenantID) || len(p.lines) == 0 {
		return tg.ErrPolicy
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer rollbackTx(tx)
	for _, line := range p.lines {
		a := line.stamp
		_, err = tx.ExecContext(ctx, `UPDATE synthetic_preview_approval SET withdrawn=TRUE
WHERE tenant=? AND line_id=? AND generation=? AND digest=?`, s.tenantID, a.Line[:], a.Generation, line.digest[:])
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}
