//go:build targetinglive

package targeting

import (
	"slices"
	"strings"
	"time"
)

// SourceRequest is built by trusted assembly from the active line and clock.
// It must never be taken from client JSON. This port cannot grant identity use.
type SourceRequest struct {
	Scope       Scope
	Opportunity ID
	At          time.Time
}

// MatchSynthetic checks each opportunity before reading the minimum fields
// from an immutable local snapshot. No cache or training sink is available.
func (p Policy) MatchSynthetic(r SourceRequest, authorize func(SourceRequest, []string) bool, read func(SourceRequest, []string) Snapshot) bool {
	if r.Scope != p.scope || r.At.IsZero() || len(p.rules) == 0 {
		return false
	}
	in := Input{Scope: r.Scope, Opportunity: r.Opportunity, At: r.At}
	fields := p.required()
	if len(fields) > 0 {
		if r.Opportunity == (ID{}) || authorize == nil || read == nil || !authorize(r, slices.Clone(fields)) {
			return false
		}
		in.signals = read(r, fields)
	}
	return p.Match(in)
}

func (p Policy) required() []string {
	var fields []string
	for key := range p.rules {
		_, field, _ := strings.Cut(key, ".")
		switch field {
		case "daypart":
			continue
		case "weather":
			fields = append(fields, "region", "country")
		case "region":
			fields = append(fields, "country")
		case "version":
			fields = append(fields, "os")
		}
		fields = append(fields, field)
	}
	slices.Sort(fields)
	return slices.Compact(fields)
}
