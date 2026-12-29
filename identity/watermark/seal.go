//go:build projectionlive && financeprojection

package watermark

import "time"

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
