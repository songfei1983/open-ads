package control

import (
	"bytes"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
)

func TestAssetRegistration(t *testing.T) {
	ctx := t.Context()
	fs, m, data, reg := bannerFixture(t)
	register := tenantCall("INSERT INTO dsp_creative_asset_registry").bind(1, m.AssetRef).bind(2, reg.rows[0][0])
	upload := func(s *SQLStore) error {
		s.SetAssetStore(fs)
		got, e := s.UploadAsset(ctx, bytes.NewReader(data), m.SHA256)
		if e == nil && got != m {
			t.Errorf("registration %+v", got)
		}
		return e
	}
	verifyFailures(t, []dbCall{register, reg}, upload)
	if err := upload(contractStore(t, register, reg)); err != nil {
		t.Fatal(err)
	}
	if err := upload(contractStore(t, register, tenantCall("FROM dsp_creative_asset_registry", reg.rows[0][0], 1, 300, 250, m.MIMEType))); !errors.Is(err, assets.ErrAssetTampered) {
		t.Fatal(err)
	}
}

type draftCase struct {
	name, id       string
	create, change []dbCall
	run            func(*SQLStore, bool) (string, uint64, error)
}

func draftCases(t *testing.T) []draftCase {
	ctx := t.Context()
	fs, m, _, reg := bannerFixture(t)
	end := contractDay.Add(time.Hour)
	a := Advertiser{ID: ctlItem, Status: "active", DefaultCurrency: "USD", Version: 2}
	c := Campaign{ID: ctlCampaign, AdvertiserID: a.ID, Status: "active", StartsAt: contractDay, EndsAt: &end, Version: 2}
	ad := CreativeInput{ID: ctlCreative, Status: "active", AssetRef: m.AssetRef, LandingURL: landing, Version: 2}
	li := LineItem{ID: ctlItem, CampaignID: c.ID, Status: "active", BidCPMMicros: 10, DailyBudgetMicros: 50, LifetimeBudgetMicros: 100, Currency: "USD", CreativeIDs: []string{ad.ID}, Targeting: Targeting{PaceDaily: true}, Version: 2}
	del := resourceCall("DELETE FROM line_item_creative", li.ID)
	link := resourceCall("INSERT INTO line_item_creative", li.ID).bind(2, raw(ad.ID))
	target := func() dbCall { return resourceCall("INSERT INTO line_item_targeting_version", li.ID) }
	begin, commit := call("BEGIN"), call("COMMIT")
	update := func(table, id string, index int) dbCall {
		return call("UPDATE "+table+" SET").bind(index, raw(ctlTenant)).bind(index+1, raw(id))
	}
	return []draftCase{
		{"advertiser", a.ID, []dbCall{resourceCall("INSERT INTO advertiser", a.ID).bind(3, "USD")}, []dbCall{begin, resourceCall("FROM advertiser", a.ID, 2), update("advertiser", a.ID, 3), commit},
			func(s *SQLStore, edit bool) (string, uint64, error) {
				var v Advertiser
				var e error
				if edit {
					v, e = s.UpdateAdvertiser(ctx, a.ID, a)
				} else {
					v, e = s.CreateAdvertiser(ctx, a)
				}
				return v.ID, v.Version, e
			}},
		{"campaign", c.ID, []dbCall{resourceCall("INSERT INTO campaign", c.ID).bind(2, raw(a.ID)).bind(5, end)}, []dbCall{begin, resourceCall("FROM campaign", c.ID, 2), update("campaign", c.ID, 5).bind(0, raw(a.ID)), commit},
			func(s *SQLStore, edit bool) (string, uint64, error) {
				var v Campaign
				var e error
				if edit {
					v, e = s.UpdateCampaign(ctx, c.ID, c)
				} else {
					v, e = s.CreateCampaign(ctx, c)
				}
				return v.ID, v.Version, e
			}},
		{"creative", ad.ID, []dbCall{reg, resourceCall("INSERT INTO creative", ad.ID).bind(4, m.AssetRef)}, []dbCall{reg, begin, resourceCall("FROM creative", ad.ID, 2), update("creative", ad.ID, 8).bind(2, m.AssetRef), commit},
			creativeWriter(t, fs, m, ad)},
		{"line_item", li.ID, []dbCall{begin, resourceCall("INSERT INTO line_item (", li.ID).bind(2, raw(c.ID)), target().bind(2, []byte(`{"pace_daily":true}`)), del, link, commit}, []dbCall{begin, resourceCall("SELECT version, targeting_version", li.ID, 2, 8), update("line_item", li.ID, 10).bind(8, int64(9)), target().bind(2, int64(9)), del, link, commit},
			func(s *SQLStore, edit bool) (string, uint64, error) {
				var v LineItem
				var e error
				if edit {
					v, e = s.UpdateLineItem(ctx, li.ID, li)
				} else {
					v, e = s.CreateLineItem(ctx, li)
				}
				return v.ID, v.Version, e
			}},
	}
}
func TestDraftWrites(t *testing.T) {
	for _, tc := range draftCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			for i, plan := range [][]dbCall{tc.create, tc.change} {
				verifyFailures(t, plan, func(s *SQLStore) error { _, _, e := tc.run(s, i == 1); return e })
				id, v, e := tc.run(contractStore(t, plan...), i == 1)
				if e != nil || id != tc.id || v != []uint64{1, 3}[i] {
					t.Fatalf("%s v%d %v", id, v, e)
				}
			}
			checkStaleDraft(t, tc)
		})
	}
}

func checkStaleDraft(t *testing.T, tc draftCase) {
	for i, step := range tc.change {
		if step.match != "BEGIN" {
			continue
		}
		for _, want := range []error{ErrVersionConflict, ErrNotFound} {
			prefix := append([]dbCall{}, tc.change[:i+2]...)
			lock := &prefix[i+1]
			row := append([]driver.Value{}, lock.rows[0]...)
			row[0] = 3
			lock.rows = [][]driver.Value{row}
			if errors.Is(want, ErrNotFound) {
				lock.rows = nil
			}
			if _, _, e := tc.run(contractStore(t, append(prefix, call("ROLLBACK"))...), true); !errors.Is(e, want) {
				t.Fatalf("want %v got %v", want, e)
			}
		}
	}
}
func TestDraftCatalogReads(t *testing.T) {
	end := contractDay.Add(time.Hour)

	var advertisers []Advertiser
	readAdmin(t, "advertisers", &advertisers, tenantCall("FROM advertiser a", raw(ctlItem), "active", "USD", 2))
	if len(advertisers) != 1 || advertisers[0].ID != ctlItem {
		t.Fatal(advertisers)
	}
	var campaigns []Campaign
	readAdmin(t, "campaigns", &campaigns, tenantCall("FROM campaign c", raw(ctlCampaign), raw(ctlItem), "active", contractDay, end, 2, "ABC:pending"))
	if len(campaigns) != 1 || campaigns[0].ConfigVersion != "abc" || campaigns[0].PublishStatus != "pending" || campaigns[0].EndsAt == nil {
		t.Fatal(campaigns)
	}
	var creatives []Creative
	readAdmin(t, "creatives", &creatives, tenantCall("FROM creative c", raw(ctlCreative), "active", "image/png", "ref", []byte{255}, 300, 250, landing, 2, nil))
	if len(creatives) != 1 || creatives[0].AssetSHA256 != "ff" || creatives[0].PublishStatus != "draft" {
		t.Fatal(creatives)
	}
}
func TestLineAndBudgetReads(t *testing.T) {
	end := contractDay.Add(time.Hour)

	var lines []LineItem
	readAdmin(t, "line-items", &lines, tenantCall("FROM line_item li", raw(ctlItem), raw(ctlCampaign), "active", 10, "USD", 50, 100, contractDay, end, 2, placement, "ABC:published"), tenantCall("FROM line_item_creative", raw(ctlItem), raw(ctlCreative)))
	if len(lines) != 1 || len(lines[0].CreativeIDs) != 1 || lines[0].CreativeIDs[0] != ctlCreative || !lines[0].Targeting.PaceDaily || lines[0].PublishStatus != "published" {
		t.Fatal(lines)
	}
	var budgets []BudgetSummary
	b := tenantCall("FROM budget_account", raw(ctlItem), "daily", contractDay, "USD", 50, 20, 40, 5, end).bind(1, raw(ctlTenant))
	b.rows = append(b.rows, []driver.Value{raw(ctlItem), "lifetime", contractDay, "USD", 100, 20, 40, 5, nil})
	readAdmin(t, "budgets", &budgets, b)
	if len(budgets) != 2 || budgets[0].AvailableMicros != 0 || budgets[0].Status != "depleted" || budgets[0].GraceHeldMicros != 5 || budgets[1].AvailableMicros != 40 {
		t.Fatal(budgets)
	}
}
func TestQuarantineAndStatus(t *testing.T) {
	end := contractDay.Add(time.Hour)

	var records []QuarantineRecord
	readAdmin(t, "quarantine", &records, tenantCall("FROM dsp_notice_quarantine", raw(ctlItem), raw(ctlCampaign), raw(ctlCreative), "win", "late", "resolved", contractDay, end, "reviewed", "service:dsp-admin"))
	if len(records) != 1 || records[0].ResolutionPrincipal != "service:dsp-admin" || records[0].ResolutionReason != "reviewed" || records[0].ResolvedAt != end.Format(time.RFC3339) {
		t.Fatal(records)
	}
	var status ConfigStatus
	readAdmin(t, "status", &status, tenantCall("FROM dsp_config_manifest_clock", 7), tenantCall("FROM dsp_config_outbox", 3))
	if status.TenantID != ctlTenant || status.ManifestVersion != 7 || status.OutboxPendingCount != 3 {
		t.Fatal(status)
	}
	lookup := resourceCall("SELECT status FROM dsp_notice_quarantine", ctlItem, "pending")
	write := call("UPDATE dsp_notice_quarantine").bind(0, "reviewed").bind(1, raw(ctlTenant)).bind(2, raw(ctlItem))
	resolve := func(s *SQLStore) error { return s.ResolveQuarantine(t.Context(), ctlItem, " reviewed ") }
	verifyFailures(t, []dbCall{lookup, write}, resolve)
	s := contractStore(t, lookup, write, resourceCall("FROM dsp_notice_quarantine", ctlItem, "resolved"))
	if err := resolve(s); err != nil {
		t.Fatal(err)
	}
	if err := s.ResolveQuarantine(t.Context(), ctlItem, "replacement"); err != nil {
		t.Fatal(err)
	}
	if err := resolve(contractStore(t, resourceCall("FROM dsp_notice_quarantine", ctlItem))); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := s.ResolveQuarantine(t.Context(), ctlItem, strings.Repeat("x", 513)); !errors.Is(err, ErrInvalidConfiguration) {
		t.Fatal(err)
	}
}

func creativeWriter(t *testing.T, fs *assets.FileStore, m assets.Metadata, ad CreativeInput) func(*SQLStore, bool) (string, uint64, error) {
	ctx := t.Context()
	return func(s *SQLStore, edit bool) (string, uint64, error) {
		s.SetAssetStore(fs)
		var v Creative
		var e error
		if edit {
			v, e = s.UpdateCreative(ctx, ad.ID, ad)
		} else {
			v, e = s.CreateCreative(ctx, ad)
		}
		if e == nil && (v.AssetSHA256 != m.SHA256 || v.Width != 300) {
			t.Errorf("creative %+v", v)
		}
		return v.ID, v.Version, e
	}
}

func readAdmin(t *testing.T, path string, out any, steps ...dbCall) {
	t.Helper()
	adminCall(t, NewHandler(contractStore(t, steps...), "test-admin"), "GET", path, nil, 200, out)
}

func TestStatusUnavailable(t *testing.T) {
	clock := tenantCall("FROM dsp_config_manifest_clock", 7)
	queue := tenantCall("FROM dsp_config_outbox", 3)
	fault := errors.New("private SQL failure")
	for _, plan := range [][]dbCall{
		{clock.fail(fault), queue}, {clock, queue.fail(fault)}, {clock.fail(fault), queue.fail(fault)},
	} {
		var result map[string]any
		adminCall(t, NewHandler(contractStore(t, plan...), "test-admin"), "GET", "status", nil, 503, &result)
		if result["manifest_version"] != nil || result["outbox_pending_count"] != nil {
			t.Fatal(result)
		}
	}
	var fresh ConfigStatus
	readAdmin(t, "status", &fresh, tenantCall("FROM dsp_config_manifest_clock"), tenantCall("FROM dsp_config_outbox", 0))
	if fresh.ManifestVersion != 0 || fresh.OutboxPendingCount != 0 || fresh.TenantID != ctlTenant {
		t.Fatal(fresh)
	}
}
