//go:build targetinglive

package targeting

import (
	"slices"
	"testing"
	"time"
)

func TestAuthorizedProjection(t *testing.T) {
	p := mustCompile(t, `{"version":1,"include.weather":["rain"],"exclude.country":["JP"]}`)
	req := SourceRequest{Scope: scope, Opportunity: ID{4}, At: instant}
	allowed := true
	calls := 0
	check := func(r SourceRequest, fields []string) bool {
		if r != req || !slices.Equal(fields, []string{"country", "region", "weather"}) {
			t.Fatal("overcollection")
		}
		fields[0] = "subject"
		return allowed
	}
	read := func(r SourceRequest, fields []string) Snapshot {
		calls++
		if r != req || !slices.Equal(fields, []string{"country", "region", "weather"}) {
			t.Fatal("mutated projection")
		}
		return fixture().signals
	}
	if !p.MatchSynthetic(req, check, read) || calls != 1 {
		t.Fatal("authorized")
	}
	allowed = false
	if p.MatchSynthetic(req, check, read) || p.MatchSynthetic(req, nil, read) || p.MatchSynthetic(req, check, nil) || calls != 1 {
		t.Fatal("read after denial")
	}
	other := req
	other.Scope.Revision++
	if p.MatchSynthetic(other, check, read) || calls != 1 {
		t.Fatal("wrong scope")
	}
	clock := mustCompile(t, `{"version":1,"zone":"UTC","include.daypart":["Sun 06:00-07:00"]}`)
	if !clock.MatchSynthetic(req, nil, read) || calls != 1 {
		t.Fatal("daypart should not read signals")
	}
}
func TestSourceMismatch(t *testing.T) {
	p := mustCompile(t, `{"version":1,"include.version":["ios/17.1"]}`)
	req := SourceRequest{Scope: scope, Opportunity: ID{4}, At: instant}
	stale := fixture().signals
	stale.Until = instant.Add(-time.Minute)
	if p.MatchSynthetic(req, func(_ SourceRequest, fields []string) bool { return slices.Equal(fields, []string{"os", "version"}) }, func(SourceRequest, []string) Snapshot { return stale }) {
		t.Fatal("expired")
	}
}
