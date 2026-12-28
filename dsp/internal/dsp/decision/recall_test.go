package decision

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
)

func inventory(n int, version string) *snapshot.Manifest {
	c := domain.Campaign{ID: "c", Active: true}
	m := &snapshot.Manifest{Version: version, Campaigns: map[string]domain.Campaign{}, LineItems: map[string]domain.LineItem{},
		Creatives: map[string]domain.Creative{"ad": {ID: "ad", Active: true, AssetMeta: domain.AssetMeta{MIMEType: "image/png", SizeKB: 1, Hash: "hash", AssetRef: "ref", Host: "assets.example.com"}}}}
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("line-%05d", i)
		item := domain.LineItem{ID: id, CampaignID: "c", CreativeIDs: []string{"ad"}, Active: true, Currency: "USD", BidCPMMicros: int64(i%13+1) * 1000000}
		if i%23 != 0 {
			item.SiteDomains = []string{fmt.Sprintf("site%d.test", i%101)}
		}
		if i%5 != 0 {
			item.BannerWidth, item.BannerHeight = 300, 250
		}
		if i%3 == 0 {
			item.IncludeSegments = []string{"a", "b"}
		}
		if i%7 == 0 {
			item.ExcludeSegments = []string{"c"}
		}
		c.LineItemIDs = append(c.LineItemIDs, id)
		m.LineItems[id] = item
	}
	m.Campaigns[c.ID] = c
	return m
}

func scan(m *snapshot.Manifest, host string, size domain.BannerSize, seg map[string]bool) []string {
	var ids []string
	for id, item := range m.LineItems {
		if matchesTargeting(item, host, "", size.Width, size.Height) && matchesAudience(item, seg) {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool {
		a, b := m.LineItems[ids[i]], m.LineItems[ids[j]]
		return a.BidCPMMicros > b.BidCPMMicros || a.BidCPMMicros == b.BidCPMMicros && a.ID < b.ID
	})
	return ids
}

func TestRecallMatchesScan(t *testing.T) {
	for _, n := range []int{100, 1000, 10000} {
		m := inventory(n, fmt.Sprintf("scan-%d", n))
		if err := snapshot.Register(m); err != nil {
			t.Fatal(err)
		}
		for _, host := range []string{"site7.test", "missing.test", ""} {
			for _, size := range []domain.BannerSize{{Width: 300, Height: 250}, {Width: 728, Height: 90}} {
				for _, seg := range []map[string]bool{nil, {"a": true, "b": true}, {"a": true, "c": true}} {
					assertRecallMatchesScan(t, m, host, size, seg)
				}
			}
		}
		loaded, err := snapshot.Load(m.Version)
		if err != nil || loaded.LineItems["line-00000"].CreativeIDs[0] != "ad" {
			t.Fatal("mutable index")
		}
	}
}

type countingReserver struct {
	*lease.BudgetAllocator
	attempts int
	failure  error
}

func (r *countingReserver) ReserveForBid(ctx context.Context, id string, demands []lease.Demand, now time.Time) (lease.Reservation, error) {
	r.attempts++
	if r.failure != nil {
		return lease.Reservation{}, r.failure
	}
	return r.BudgetAllocator.ReserveForBid(ctx, id, demands, now)
}

func TestFallbackOnlyOnCertainFailure(t *testing.T) {
	m := registerFallbackInventory(t)
	r := &countingReserver{BudgetAllocator: lease.NewBudgetAllocator()}
	for _, scope := range []string{"daily", "lifetime"} {
		if err := r.InstallLease("line-00001:"+scope, scope, 2000, time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	f := FixtureDecisioner{ManifestVersion: m.Version, Reserver: r, Whitelist: []domain.WhiteListEntry{{Host: "assets.example.com", MIME: "image/png"}}}
	req := Request{ID: "a", Currencies: []string{"USD"}, ImpressionCount: 1, BannerWidth: 300, BannerHeight: 250}
	if got, err := f.Decide(t.Context(), req); err != nil || !got.NoBid || r.attempts != 1 {
		t.Fatal("default changed")
	}
	f.BudgetFallback = true
	r.failure = errors.New("uncertain")
	if _, err := f.Decide(t.Context(), req); err == nil || r.attempts != 2 {
		t.Fatal("retried uncertain result")
	}
	r.failure = nil
	got, err := f.Decide(t.Context(), req)
	if err != nil || got.NoBid || got.CandidateLineItemID != "line-00001" || r.attempts != 4 {
		t.Fatalf("unexpected fallback: %+v %v", got, err)
	}
	if again, err := f.Decide(t.Context(), req); err != nil || !again.NoBid || r.attempts != 6 {
		t.Fatal("overspent or retried more than once")
	}
}

func BenchmarkRecall(b *testing.B) {
	for _, n := range []int{100, 1000, 10000} {
		m := inventory(n, fmt.Sprintf("bench-%d", n))
		if err := snapshot.Register(m); err != nil {
			b.Fatal(err)
		}
		size := domain.BannerSize{Width: 300, Height: 250}
		b.Run(fmt.Sprintf("scan/%d", n), func(b *testing.B) {
			for b.Loop() {
				scan(m, "site7.test", size, nil)
			}
		})
		b.Run(fmt.Sprintf("index/%d", n), func(b *testing.B) {
			for b.Loop() {
				for c := range snapshot.Recall(m.Version, "site7.test", size, nil) {
					if matchesTargeting(c.Item, "site7.test", "", 300, 250) && matchesAudience(c.Item, nil) {
						break
					}
				}
			}
		})
	}
}

func assertRecallMatchesScan(t *testing.T, m *snapshot.Manifest, host string, size domain.BannerSize, seg map[string]bool) {
	t.Helper()
	var got []string
	for candidate := range snapshot.Recall(m.Version, host, size, seg) {
		item := candidate.Item
		if matchesTargeting(item, host, "", size.Width, size.Height) && matchesAudience(item, seg) {
			got = append(got, item.ID)
		}
		item.CreativeIDs[0] = "changed"
	}
	want := scan(m, host, size, seg)
	if !slices.Equal(got, want) {
		t.Fatalf("%d %s %v %v: got %d want %d", len(m.LineItems), host, size, seg, len(got), len(want))
	}
}

func registerFallbackInventory(t *testing.T) *snapshot.Manifest {
	t.Helper()
	m := inventory(3, "fallback")
	for id, item := range m.LineItems {
		item.SiteDomains = nil
		item.IncludeSegments = nil
		item.ExcludeSegments = nil
		m.LineItems[id] = item
	}
	if err := snapshot.Register(m); err != nil {
		t.Fatal(err)
	}
	return m
}
