package snapshot

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
)

func isolateStore(t *testing.T) {
	t.Helper()
	manifestStore.Lock()
	old, current := manifestStore.byVersion, manifestStore.current
	manifestStore.byVersion = make(map[string]*Manifest)
	manifestStore.current = ""
	manifestStore.Unlock()
	t.Cleanup(func() {
		manifestStore.Lock()
		defer manifestStore.Unlock()
		manifestStore.byVersion, manifestStore.current = old, current
	})
}

func projection(v string) *Manifest {
	end := time.Unix(100, 0)
	return &Manifest{Version: v,
		Campaigns: map[string]domain.Campaign{"c": {ID: "c", LineItemIDs: []string{v}, EndsAt: &end}},
		LineItems: map[string]domain.LineItem{v: {ID: v, CampaignID: "c", CreativeIDs: []string{v}, SiteDomains: []string{" News.Test. "}, IncludeSegments: []string{"a", "b"}, BannerSizes: []domain.BannerSize{{Width: 300, Height: 250}}}},
		Creatives: map[string]domain.Creative{v: {ID: v}},
	}
}

func TestActivatePreservesProjection(t *testing.T) {
	isolateStore(t)
	if _, _, err := LoadCurrent(); err == nil {
		t.Fatal("unexpected active version")
	}
	const old = "00000000000000000001"
	const next = "00000000000000000002"
	if err := Activate(projection(old)); err != nil {
		t.Fatal(err)
	}
	size := domain.BannerSize{Width: 300, Height: 250}
	seg := map[string]bool{"a": true, "b": true}
	pinned := Recall("", "news.test", size, seg)
	broken := projection(next)
	delete(broken.Creatives, next)
	for _, bad := range []*Manifest{nil, {}, broken} {
		if err := Activate(bad); err == nil {
			t.Fatal("invalid projection accepted")
		}
		m, v, err := LoadCurrent()
		if err != nil || v != old || m.Creatives[old].ID != old {
			t.Fatalf("lost active projection: %s %v", v, err)
		}
	}
	if err := Activate(projection(next)); err != nil {
		t.Fatal(err)
	}
	if err := Activate(projection(old)); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("rollback: %v", err)
	}
	if _, err := Load(old); err == nil || CurrentVersion() != next {
		t.Fatal("old version still available")
	}
	if len(slices.Collect(Recall(old, "news.test", size, seg))) != 0 {
		t.Fatal("missing version fell back to current")
	}
	if got := slices.Collect(pinned); len(got) != 1 || got[0].Item.ID != old {
		t.Fatalf("pinned: %v", got)
	}
	checkDetachedRecall(t, next, size, seg)
}

func checkDetachedRecall(t *testing.T, next string, size domain.BannerSize, seg map[string]bool) {
	t.Helper()
	for c := range Recall("", "news.test", size, seg) {
		if c.Campaign.LineItemIDs != nil || c.Creatives[next].ID != next {
			t.Fatal("wrong projection")
		}
		*c.Campaign.EndsAt = time.Time{}
		c.Item.CreativeIDs[0] = "changed"
		delete(c.Creatives, next)
		break
	}
	got := slices.Collect(Recall("", "news.test", size, seg))
	if len(got) != 1 || got[0].Item.CreativeIDs[0] != next || got[0].Creatives[next].ID != next || got[0].Campaign.EndsAt.Unix() != 100 {
		t.Fatalf("candidate leaked mutations: %v", got)
	}
}

func TestConcurrentActivation(t *testing.T) {
	isolateStore(t)
	if err := Activate(projection(fmt.Sprintf("%032x", 0))); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 100 {
			m, v, err := LoadCurrent()
			if err != nil || m.Version != v || m.Campaigns["c"].LineItemIDs[0] != v || m.LineItems[v].CreativeIDs[0] != v || m.Creatives[v].ID != v {
				t.Errorf("read %d: inconsistent version %q: %v", i, v, err)
				return
			}
		}
	}()
	defer func() { <-done }()
	for i := 1; i <= 32; i++ {
		if err := Activate(projection(fmt.Sprintf("%032x", i))); err != nil {
			t.Fatal(err)
		}
	}
	if err := Activate(projection(fmt.Sprintf("%032x", 15))); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("hex rollback: %v", err)
	}
}

func TestRecallSmallestUnion(t *testing.T) {
	isolateStore(t)
	m := projection("x")
	for _, id := range []string{"a", "b", "c", "d"} {
		line := projection(id).LineItems[id]
		line.IncludeSegments = []string{id}
		line.BidCPMMicros = 10
		m.LineItems[id] = line
		m.Creatives[id] = domain.Creative{ID: id}
	}
	m.Campaigns["c"] = domain.Campaign{ID: "c", LineItemIDs: []string{"x", "a", "b", "c", "d"}}
	if err := Activate(m); err != nil {
		t.Fatal(err)
	}
	segments := map[string]bool{"a": true, "b": true, "missing": true}
	size := domain.BannerSize{Width: 300, Height: 250}
	var ids []string
	for c := range Recall("", "news.test", size, segments) {
		ids = append(ids, c.Item.ID)
	}
	if !slices.Equal(ids, []string{"a", "b", "x"}) {
		t.Fatalf("ranked segment union: %v", ids)
	}
	if got := slices.Collect(Recall("", "news.test", domain.BannerSize{Width: 1, Height: 1}, segments)); len(got) != 0 {
		t.Fatal("unexpected size match")
	}
}
