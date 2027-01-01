//go:build targetinglive

package decision

import (
	"encoding/hex"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
)

var contextTenant = tg.ID{7}
var contextKey = tg.Edition{Tenant: contextTenant, Manifest: "synthetic-v1"}

func exampleManifest() *snapshot.Manifest {
	return &snapshot.Manifest{Version: contextKey.Manifest, Campaigns: map[string]domain.Campaign{}, LineItems: map[string]domain.LineItem{}, Creatives: map[string]domain.Creative{"creative": {ID: "creative", Active: true, AssetMeta: domain.AssetMeta{Host: "asset.test", MIMEType: "image/png", Hash: "synthetic", AssetRef: "synthetic", SizeKB: 1}}}}
}
func addLine(m *snapshot.Manifest, id tg.ID, price int64) {
	key := hex.EncodeToString(id[:])
	c := m.Campaigns["campaign"]
	c.ID = "campaign"
	c.Active = true
	c.LineItemIDs = append(c.LineItemIDs, key)
	m.Campaigns[c.ID] = c
	m.LineItems[key] = domain.LineItem{ID: key, CampaignID: c.ID, BidCPMMicros: price, Active: true, CreativeIDs: []string{"creative"}, SiteDomain: "example.test", BannerWidth: 300, BannerHeight: 250}
}
func contextRequest() Request {
	return Request{ID: "05000000000000000000000000000000", ImpressionCount: 1, SiteDomain: "example.test", BannerWidth: 300, BannerHeight: 250}
}
func TestContextPreview(t *testing.T) {
	m := exampleManifest()
	configs := map[string]ContextRule{}
	for _, n := range []byte{3, 2, 1} {
		id := tg.ID{n}
		addLine(m, id, 100)
		configs[hex.EncodeToString(id[:])] = ContextRule{Scope: tg.Scope{Tenant: contextTenant, Line: id, Revision: 1}, Raw: []byte(`{"version":1,"zone":"UTC","include.daypart":["Sun 00:00-12:00"]}`)}
	}
	w := []domain.WhiteListEntry{{Host: "asset.test", MIME: "image/png"}}
	b, err := CompilePreview(contextKey, m, configs, w)
	if err != nil {
		t.Fatal(err)
	}
	w[0].Host = "other"
	delete(m.Creatives, "creative")
	q := tg.Query{Edition: contextKey, Opportunity: tg.ID{5}, At: time.Date(2026, 3, 8, 7, 0, 0, 0, time.UTC)}
	r := contextRequest()
	got, err := b.Preview(t.Context(), r, q, tg.Source{})
	if err != nil || len(got.IDs) != 3 || got.Winner.CandidateLineItemID != got.IDs[0] || !got.Winner.NoBid || got.IDs[0] != "01000000000000000000000000000000" {
		t.Fatal(got, err)
	}
	r.SiteDomain = "other.test"
	got, err = b.Preview(t.Context(), r, q, tg.Source{})
	if err != nil || !got.Winner.NoBid || got.Winner.Candidate {
		t.Fatal(got, err)
	}
	if _, err = CompilePreview(contextKey, exampleManifest(), configs, w); err == nil {
		t.Fatal("unbound")
	}
}

func TestInvalidPreview(t *testing.T) {
	m := exampleManifest()
	id := tg.ID{2}
	addLine(m, id, 1)
	key := hex.EncodeToString(id[:])
	cfg := ContextRule{Scope: tg.Scope{Tenant: contextTenant, Line: id, Revision: 1}, Raw: []byte(`{"version":2}`)}
	for _, edit := range []func(*ContextRule){func(*ContextRule) {}, func(c *ContextRule) { c.Scope.Tenant[0]++ }, func(c *ContextRule) { c.Scope.Line[1]++ }} {
		bad := cfg
		edit(&bad)
		if _, err := CompilePreview(contextKey, m, map[string]ContextRule{key: bad}, nil); err == nil {
			t.Fatal("bad rule")
		}
	}
	delete(m.Creatives, "creative")
	if _, err := CompilePreview(contextKey, m, map[string]ContextRule{key: cfg}, nil); err == nil {
		t.Fatal("bad manifest")
	}
	var b *PreviewBook
	got, err := b.Preview(t.Context(), contextRequest(), tg.Query{}, tg.Source{})
	if err != nil || !got.Winner.NoBid {
		t.Fatal("nil book")
	}
}
