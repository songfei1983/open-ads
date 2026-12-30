//go:build projectionlive && financeprojection

// Package cohort binds the closed synthetic HTTP batch to its two primaries.
// It neither issues consent nor establishes seven-day maturity.
package cohort

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/songfei1983/open-ads/identity/watermark"
)

const Duration = 6 * time.Second

// Manifest is built by the trusted fixture from the approved plan, a start
// pinned before traffic and the exact consent-bound signed order batch.
type Manifest struct {
	Tenant, Publisher, Placement, Seat, Creative, Advertiser, Campaign, Line [16]byte
	Start                                                                    time.Time
	Batch                                                                    [32]byte
}

func (m Manifest) Binding() [32]byte {
	b, err := json.Marshal(m)
	if err != nil {
		return [32]byte{}
	}
	return sha256.Sum256(append([]byte("paired/v1/USD/"), b...))
}

func (m Manifest) Pin(ssp, dsp uint64) watermark.Pair {
	id := hex.EncodeToString(m.Tenant[:])
	end := m.Start.Add(Duration)
	return watermark.Pair{
		Supply: watermark.SealBinding{Tenant: id, Source: "ssp", Start: m.Start, End: end, Tail: ssp, Revision: ssp},
		Demand: watermark.SealBinding{Tenant: id, Source: "dsp", Start: m.Start, End: end, Tail: 2, Revision: dsp},
	}
}

func (m Manifest) accepts(p watermark.Pair) bool {
	s, d := p.Supply.Revision, p.Demand.Revision
	return (s == 3 || s == 4) && (d == 2 || d == 3) && p == m.Pin(s, d) && m.Start.Location() == time.UTC && m.Start.Nanosecond() == 0 && !m.Start.IsZero() && m.Batch != [32]byte{} && m.Binding() != [32]byte{}
}

type Sources struct {
	Supply, Demand watermark.Reader
	Manifest       Manifest
}

var errOpen = errors.New("unconfirmed synthetic cohort")

// Check brackets the contiguous-prefix read with independent current reads
// of both monotonic streams. No shared transaction or reusable permission.
func (s Sources) Check(ctx context.Context, p watermark.Pair) watermark.State {
	if !s.Manifest.accepts(p) || s.Supply == nil || s.Demand == nil {
		return watermark.Unknown
	}
	first := s.current(ctx)
	if first != p {
		return watermark.Pending
	}
	cut, status := watermark.Read(ctx, s.Supply, s.Demand, p.Supply.Tenant)
	if status != watermark.Confirmed {
		return watermark.Pending
	}
	return p.Check(cut, s.current(ctx))
}

func (s Sources) current(ctx context.Context) watermark.Pair {
	return watermark.Pair{Supply: s.read(ctx, s.Supply, "ssp"), Demand: s.read(ctx, s.Demand, "dsp")}
}

func (s Sources) read(ctx context.Context, db watermark.Reader, source string) watermark.SealBinding {
	key := s.Manifest.Binding()
	var v watermark.SealBinding
	err := db.QueryRowContext(ctx, `SELECT LOWER(HEX(tenant_id)),sealed_source,sealed_start,sealed_end,sealed_revision,sealed_tail FROM synthetic_stream
 WHERE tenant_id=? AND sealed_source=? AND sealed_scope=? AND sealed_revision=revision AND sealed_tail=tail AND ack=tail`,
		s.Manifest.Tenant[:], source, key[:]).Scan(&v.Tenant, &v.Source, &v.Start, &v.End, &v.Revision, &v.Tail)
	if err != nil {
		return watermark.SealBinding{}
	}
	return v
}
