//go:build projectionlive && financeprojection

package watermark

import (
	"testing"
	"time"
)

func TestSealBinding(t *testing.T) {
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	current := SealBinding{"00000000000000000000000000000001", "ssp", start, start.Add(7 * 24 * time.Hour), 3, 2}
	if !current.Matches(current) {
		t.Fatal("valid binding")
	}
	for _, change := range []func(*SealBinding){
		func(s *SealBinding) { s.Revision-- },
		func(s *SealBinding) { s.Tenant = "00000000000000000000000000000002" },
		func(s *SealBinding) { s.Source = "dsp" },
		func(s *SealBinding) { s.Tail++ },
		func(s *SealBinding) { s.End = s.End.Add(time.Second) },
	} {
		old := current
		change(&old)
		if old.Matches(current) {
			t.Fatal("substituted binding")
		}
	}
	if (SealBinding{}).Matches(SealBinding{}) {
		t.Fatal("empty binding")
	}
}
