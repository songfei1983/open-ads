//go:build targetinglive

package decision

import (
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
)

type referenceLine struct {
	candidate snapshot.Candidate
	rule      tg.Policy
	scope     tg.Scope
}

func syntheticID(n int) (id tg.ID) { binary.BigEndian.PutUint64(id[8:], uint64(n)); return id }

func dataSet(t *testing.T, n int, rng *rand.Rand) (*PreviewBook, []referenceLine, FixtureDecisioner) {
	t.Helper()
	m := exampleManifest()
	rules := map[string]ContextRule{}
	templates := []string{
		`"include.region":["US-CA","US-NY"],"exclude.country":["JP"]`,
		`"include.country":["JP","US"],"exclude.region":["US-NY"]`,
		`"include.country":["US"],"zone":"America/New_York","include.daypart":["Sat 22:00-02:00","Sun 01:00-02:00"]`,
		`"include.country":["US"],"zone":"America/New_York","exclude.daypart":["Sun 02:00-03:00"]`,
		`"exclude.country":["US"],"include.language":["ja","en"]`,
		`"include.language":["en"],"exclude.language":["en"],"include.os":["ios"]`,
		`"include.device":["mobile"],"include.version":["ios/17.1"],"exclude.carrier":["test-b"]`,
		`"include.country":["JP"],"include.weather":["rain"]`,
		`"include.os":["android"],"include.device":["tablet","mobile"]`,
	}
	for _, i := range rng.Perm(n) {
		id := syntheticID(i + 1)
		addLine(m, id, int64(rng.Intn(9)+1))
		key := hex.EncodeToString(id[:])
		item := m.LineItems[key]
		item.Active = i%13 != 0
		if i%7 == 0 {
			item.PagePathPrefixes = []string{"/sports"}
		}
		m.LineItems[key] = item
		raw := fmt.Sprintf(`{"version":1,%s}`, templates[rng.Intn(len(templates))])
		rules[key] = ContextRule{tg.Scope{Tenant: contextTenant, Line: id, Revision: uint64(i%3 + 1)}, []byte(raw)}
	}
	engine := FixtureDecisioner{Whitelist: []domain.WhiteListEntry{{Host: "asset.test", MIME: "image/png"}}}
	book, err := CompilePreview(contextKey, m, rules, engine.Whitelist)
	if err != nil {
		t.Fatal(err)
	}
	return book, reference(t, m, rules), engine
}

// Independent traversal and sort. Neither buildIndex nor postings are used.
func reference(t *testing.T, m *snapshot.Manifest, rules map[string]ContextRule) []referenceLine {
	t.Helper()
	all := make([]referenceLine, 0, len(m.LineItems))
	for id, line := range m.LineItems {
		r := rules[id]
		p, err := tg.Compile(r.Scope, r.Raw)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, referenceLine{snapshot.Candidate{Item: line, Campaign: m.Campaigns[line.CampaignID], Creatives: m.Creatives}, p, r.Scope})
	}
	slices.SortFunc(all, func(a, b referenceLine) int {
		x, y := a.candidate.Item, b.candidate.Item
		if x.BidCPMMicros != y.BidCPMMicros {
			return cmp.Compare(y.BidCPMMicros, x.BidCPMMicros)
		}
		return cmp.Compare(x.ID, y.ID)
	})
	return all
}

func fullScan(all []referenceLine, f FixtureDecisioner, q tg.Query, r Request, s tg.Snapshot) []string {
	var ids []string
	in := decisionInput{req: r, now: q.At, domainName: normalizeDomain(r.SiteDomain), size: domain.BannerSize{Width: 300, Height: 250}}
	// Only replay the preloaded synthetic value. No real authorization or I/O.
	for i := range all {
		a := &all[i]
		sr := tg.SourceRequest{Scope: a.scope, Opportunity: q.Opportunity, At: q.At}
		if !a.rule.MatchSynthetic(sr, func(tg.SourceRequest, []string) bool { return true }, func(tg.SourceRequest, []string) tg.Snapshot { return s }) {
			continue
		}
		if _, why := f.eligible(&in, &a.candidate); why == "" {
			ids = append(ids, a.candidate.Item.ID)
		}
	}
	return ids
}

func opportunity(i int, rng *rand.Rand) (tg.Query, Request, tg.Snapshot) {
	start := time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC)
	if i%2 == 1 {
		start = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	}
	q := tg.Query{Edition: contextKey, Opportunity: syntheticID(i + 1), At: start.Add(time.Duration(rng.Intn(31*60)) * time.Minute)}
	r := contextRequest()
	r.ID = hex.EncodeToString(q.Opportunity[:])
	r.SitePage = "/news"
	if i%3 == 0 {
		r.SitePage = "/sports"
	}
	region := []string{"US-CA", "US-NY", "JP-13"}[rng.Intn(3)]
	v := map[string]string{"country": region[:2], "region": region, "language": "ja", "device": "mobile", "os": "ios", "version": "ios/17.1", "carrier": "test-a"}
	if i%4 == 0 {
		v["os"] = "android"
		v["version"] = "android/14"
	}
	if i%5 == 0 {
		delete(v, "country")
	}
	if i%7 == 0 {
		v["carrier"] = "test-b"
	}
	if i%11 == 0 {
		v = nil
	}
	until := q.At.Add(time.Minute)
	s := tg.Snapshot{Source: "synthetic", Tenant: q.Tenant, Opportunity: q.Opportunity, From: q.At, Until: until, Values: v, Weather: tg.Forecast{Region: region, Profile: "rain", From: q.At, Until: until}}
	if i%6 == 0 {
		s.Weather.Until = q.At
	}
	return q, r, s
}

func TestFrozenContext(t *testing.T) {
	for _, n := range []int{100, 1000, 10000} {
		t.Run(fmt.Sprint(n), func(t *testing.T) { comparePreview(t, n) })
	}
}

func comparePreview(t *testing.T, n int) {
	t.Helper()
	rng := rand.New(rand.NewSource(5001))
	book, all, engine := dataSet(t, n, rng)
	var indexed, scan time.Duration
	var recalled, matched, empty int
	for i := range 1000 {
		q, r, s := opportunity(i, rng)
		checks, reads := 0, 0
		src := tg.Source{Authorize: func(tg.Query, []string) bool { checks++; return true }, Read: func(tg.Query, []string) (tg.Edition, tg.Snapshot) { reads++; return q.Edition, s }}
		start := time.Now()
		got, err := book.Preview(t.Context(), r, q, src)
		indexed += time.Since(start)
		if err != nil || checks != 1 || reads != 1 {
			t.Fatalf("request %d: %d/%d %v", i, checks, reads, err)
		}
		start = time.Now()
		want := fullScan(all, engine, q, r, s)
		scan += time.Since(start)
		winner := ""
		if len(want) > 0 {
			winner = want[0]
		} else {
			empty++
		}
		if !slices.Equal(got.IDs, want) || !got.Winner.NoBid || got.Winner.Candidate != (winner != "") || got.Winner.CandidateLineItemID != winner {
			t.Fatalf("mismatch %d, candidates %d/%d", i, len(got.IDs), len(want))
		}
		recalled += got.Recalled
		matched += len(want)
	}
	if empty == 0 || empty == 1000 || recalled >= n*1000 {
		t.Fatal("missing control")
	}
	t.Logf("seed=5001 n=%d requests=1000 scanned=%d recalled=%d eligible=%d empty=%d indexed_mean=%v reference_mean=%v", n, n*1000, recalled, matched, empty, indexed/1000, scan/1000)
}

func TestLegacyPreviewScope(t *testing.T) {
	m := exampleManifest()
	id := syntheticID(1)
	addLine(m, id, 1)
	allow := []domain.WhiteListEntry{{Host: "asset.test", MIME: "image/png"}}
	req := contextRequest()
	eligible := func() bool { return LegacyPreviewEligible(m, hex.EncodeToString(id[:]), req, time.Now().UTC(), allow) }
	if !eligible() {
		t.Fatal("expected original eligibility")
	}
	req.SiteDomain = "other.test"
	if eligible() {
		t.Fatal("bypassed domain restriction")
	}
}
