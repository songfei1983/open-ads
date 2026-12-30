//go:build projectionlive && financeprojection

package watermark

import (
	"context"
	"database/sql"
	"time"
)

// SealBinding compares metadata only. The current closed interval must
// come independently from the source authority. A match cannot issue a seal.
type SealBinding struct {
	Tenant, Source string
	Start, End     time.Time
	Tail, Revision uint64
}

func (s SealBinding) Matches(current SealBinding) bool {
	return s == current && tenantID.MatchString(s.Tenant) && (s.Source == "ssp" || s.Source == "dsp") &&
		s.Revision > 0 && s.Tail > 0 && !s.Start.IsZero() && s.Start.Location() == time.UTC && s.End.Location() == time.UTC && s.End.After(s.Start)
}

// ConfirmedDSP checks the source-local prefix inside the authority's locked
// transaction. It says nothing about closure of event time.
func ConfirmedDSP(ctx context.Context, tx *sql.Tx, v SealBinding) bool {
	return v.Source == "dsp" && v.Tail > 0 && prefix(ctx, tx, v.Tenant, v.Source) == v.Tail
}

// ConfirmedSSP checks impressions and money-free clicks on the locked stream.
func ConfirmedSSP(ctx context.Context, tx *sql.Tx, v SealBinding) bool {
	return v.Source == "ssp" && v.Tail > 0 && prefix(ctx, tx, v.Tenant, v.Source) == v.Tail
}
