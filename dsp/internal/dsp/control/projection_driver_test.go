package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"image"
	"image/png"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
)

const placement = `{"site_domains":["example.test"],"page_path_prefixes":["/news"],"banner_sizes":[{"w":300,"h":250}],"pace_daily":true}`
const landing = "https://Example.test/page"

func bannerFixture(t *testing.T) (*assets.FileStore, assets.Metadata, []byte, dbCall) {
	t.Helper()
	fs, err := assets.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := fs.Close(); err != nil {
			t.Error(err)
		}
	})
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 300, 250))); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(buf.Bytes())
	m, err := fs.Put(t.Context(), ctlTenant, bytes.NewReader(buf.Bytes()), hex.EncodeToString(digest[:]))
	if err != nil {
		t.Fatal(err)
	}
	return fs, m, buf.Bytes(), tenantCall("FROM dsp_creative_asset_registry", digest[:], m.SizeBytes, 300, 250, "image/png").bind(1, m.AssetRef)
}

func TestPublishProjectionPipeline(t *testing.T) {
	fs, m, _, registry := bannerFixture(t)
	digest := registry.rows[0][0]
	end := contractDay.Add(time.Hour)
	campaign := []dbCall{
		resourceCall("FROM campaign", ctlCampaign, raw(ctlCreative), "active", contractDay, end),
		resourceCall("FROM advertiser", ctlCreative, "active"),
	}
	creative := []dbCall{resourceCall("FROM creative", ctlCreative, "active", "image/png", m.AssetRef, digest, 300, 250, landing), registry}
	line := []dbCall{
		resourceCall("JOIN line_item_targeting_version", ctlItem, raw(ctlCampaign), "active", 4200, "USD", 100000, 200000, contractDay, end, placement),
		resourceCall("FROM campaign", ctlCampaign, "active", 7),
		tenantCall("FROM dsp_config_outbox", 1).bind(1, "campaign").bind(2, raw(ctlCampaign)).bind(3, int64(7)),
		resourceCall("JOIN creative", ctlItem, raw(ctlCreative), "active", 9),
		tenantCall("FROM dsp_config_outbox", 1).bind(1, "creative").bind(2, raw(ctlCreative)).bind(3, int64(9)),
		resourceCall("'daily'", ctlItem).bind(3, "USD").bind(4, int64(100000)),
		resourceCall("'lifetime'", ctlItem).bind(2, time.Unix(0, 0).UTC()).bind(4, int64(200000)),
	}
	projection := tenantCall("FROM dsp_published_config WHERE tenant_id = ?")
	for _, tc := range []publicationCase{
		{"campaign", ctlCampaign, 7, campaign, []dbCall{resourceCall("JOIN advertiser", ctlCampaign, "active", "active", contractDay, end)}},
		{"creative", ctlCreative, 9, creative, []dbCall{resourceCall("JOIN dsp_creative_asset_registry", ctlCreative, "active", "image/png", m.AssetRef, digest, 300, 250, landing, m.SizeBytes)}},
		{"line_item", ctlItem, 5, line, []dbCall{resourceCall("FROM line_item WHERE", ctlItem, raw(ctlCampaign), "active", 4200, "USD", 100000, 200000, contractDay, end), resourceCall("ORDER BY targeting_version DESC", ctlItem, placement), resourceCall("ORDER BY creative_id", ctlItem, raw(ctlCreative))}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			exercisePublish(t, fs, tc, &projection)
		})
	}
	if t.Failed() {
		return
	}
	checkManifest(t, projection)
	checkWhitelist(t, projection, m)
	for _, bad := range []struct {
		name, kind, id string
		steps          []dbCall
		want           error
	}{
		{"closed", "campaign", ctlCampaign, []dbCall{tenantCall("FROM campaign", raw(ctlCreative), "active", end, end)}, ErrInvalidConfiguration},
		{"paused advertiser", "campaign", ctlCampaign, []dbCall{campaign[0], tenantCall("FROM advertiser", "paused")}, ErrInvalidConfiguration},
		{"missing registry", "creative", ctlCreative, []dbCall{creative[0], tenantCall("FROM dsp_creative_asset_registry")}, assets.ErrAssetNotFound},
		{"wrong dimensions", "creative", ctlCreative, []dbCall{creative[0], tenantCall("FROM dsp_creative_asset_registry", digest, m.SizeBytes, 1, 250, "image/png")}, assets.ErrAssetTampered},
		{"zero bid", "line_item", ctlItem, []dbCall{tenantCall("JOIN line_item_targeting_version", raw(ctlCampaign), "active", 0, "USD", 100, 200, nil, nil, placement)}, ErrInvalidConfiguration},
		{"draft campaign", "line_item", ctlItem, []dbCall{line[0], line[1], tenantCall("FROM dsp_config_outbox", 0)}, ErrInvalidConfiguration},
		{"no link", "line_item", ctlItem, []dbCall{line[0], line[1], line[2], tenantCall("JOIN creative")}, ErrInvalidConfiguration},
		{"draft creative", "line_item", ctlItem, []dbCall{line[0], line[1], line[2], line[3], tenantCall("FROM dsp_config_outbox", 0)}, ErrInvalidConfiguration},
	} {
		t.Run(bad.name, func(t *testing.T) {
			steps := append([]dbCall{call("BEGIN"), resourceCall("FOR UPDATE", bad.id, 1)}, bad.steps...)
			s := contractStore(t, append(steps, call("ROLLBACK"))...)
			s.SetAssetStore(fs)
			if _, e := s.Publish(t.Context(), bad.kind, bad.id, 1); !errors.Is(e, bad.want) {
				t.Fatalf("got %v want %v", e, bad.want)
			}
		})
	}
}

type publicationCase struct {
	kind, id        string
	version         int64
	checks, payload []dbCall
}

func exercisePublish(t *testing.T, fs *assets.FileStore, tc publicationCase, projection *dbCall) {
	lock := resourceCall("SELECT version FROM "+tc.kind+" WHERE tenant_id = ? AND "+tc.kind+"_id = ? FOR UPDATE", tc.id, tc.version)
	plan := append([]dbCall{call("BEGIN"), lock}, tc.checks...)
	plan = append(plan, tenantCall("INSERT INTO dsp_config_manifest_clock"), tenantCall("SELECT manifest_version", tc.version+10))
	plan = append(plan, tc.payload...)
	write := tenantCall("INSERT INTO dsp_published_config").bind(1, tc.kind).bind(2, raw(tc.id)).bind(3, tc.version).bind(4, tc.version+10)
	event := call("INSERT INTO dsp_config_outbox").bind(1, raw(ctlTenant)).bind(2, tc.kind).bind(3, raw(tc.id)).bind(4, tc.version)
	plan = append(plan, write, event, call("COMMIT"))
	publish := func(s *SQLStore) (string, error) {
		s.SetAssetStore(fs)
		return s.Publish(t.Context(), tc.kind, tc.id, uint64(tc.version))
	}
	verifyFailures(t, plan, func(s *SQLStore) error {
		v, e := publish(s)
		if v != "" {
			t.Errorf("failed publish returned %s", v)
		}
		return e
	})
	var eventID string
	plan[len(plan)-3].capture = func(args []driver.NamedValue) {
		projection.rows = append(projection.rows, []driver.Value{tc.kind, args[2].Value, args[4].Value, args[5].Value})
	}
	plan[len(plan)-2].capture = func(args []driver.NamedValue) { eventID = hex.EncodeToString(args[0].Value.([]byte)) }
	v, err := publish(contractStore(t, plan...))
	if err != nil || len(v) != 32 || v != eventID {
		t.Fatalf("event %s vs %s: %v", v, eventID, err)
	}
	lock.rows = [][]driver.Value{{tc.version + 1}}
	if _, err := publish(contractStore(t, call("BEGIN"), lock, call("ROLLBACK"))); !errors.Is(err, ErrVersionConflict) {
		t.Fatal(err)
	}
}
func checkManifest(t *testing.T, projection dbCall) {
	manifest, err := contractStore(t, projection).LoadPublishedManifest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	li := manifest.LineItems[ctlItem]
	if manifest.Version != "00000000000000000019" || !li.Active || !li.PaceDaily || li.SitePage != "/news" || li.SiteDomain != "example.test" || li.BannerWidth != 300 || li.DailyBudgetMicros != 100000 || len(li.CreativeIDs) != 1 || li.CreativeIDs[0] != ctlCreative || !manifest.Campaigns[ctlCampaign].Active || len(manifest.Campaigns[ctlCampaign].LineItemIDs) != 1 {
		t.Fatalf("unexpected manifest %+v", manifest)
	}
}
func checkWhitelist(t *testing.T, projection dbCall, m assets.Metadata) {
	list := tenantCall("aggregate_type = 'creative'", raw(ctlCreative), 19, projection.rows[1][3])
	list.rows = append(list.rows, []driver.Value{raw(ctlItem), 20, "{}"})
	ads, err := contractStore(t, list).ListPublishedCreatives(t.Context())
	if err != nil || len(ads) != 1 || ads[0].AssetSHA256 != m.SHA256 || ads[0].LandingURLHost != "example.test" || ads[0].Version != 19 {
		t.Fatalf("%+v %v", ads, err)
	}
}
func TestProjectionFailureBoundaries(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := contractStore(t).Publish(ctx, "campaign", ctlCampaign, 1); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, kind := range []string{"campaign", "creative", "line_item", "unknown"} {
		if m, err := contractStore(t, tenantCall("FROM dsp_published_config", kind, raw(ctlItem), 1, "{")).LoadPublishedManifest(t.Context()); m != nil || err == nil {
			t.Fatal(kind)
		}
	}
	if err := contractStore(t, tenantCall("FROM dsp_published_config", "line_item", raw(ctlItem), 1, "{}")).RefreshPublished(t.Context()); err == nil {
		t.Fatal("activated orphan")
	}
	s := contractStore(t, call("BEGIN"), tenantCall("LIMIT 64 FOR UPDATE SKIP LOCKED", raw(ctlItem)), tenantCall("FROM dsp_published_config").fail(errStorage), call("ROLLBACK"), call("last_error_sanitized = 'valkey_publish_failed'").bind(1, raw(ctlTenant)).bind(2, raw(ctlItem)))
	if ok, err := s.PublishPending(t.Context(), nil); ok || !errors.Is(err, errStorage) {
		t.Fatalf("%v %v", ok, err)
	}
}
