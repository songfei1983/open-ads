package http

import (
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	"github.com/songfei1983/open-ads/identity/audience"
)

func TestSignedSegments(t *testing.T) {
	cfg := &config.Config{AudienceKey: strings.Repeat("k", 32), AdminTenantID: strings.Repeat("a", 32)}
	user := []byte(`{"data":[{"id":"openads-dmp","segment":[{"id":"demo-readers"}]}]}`)
	body := []byte(`{"user":` + string(user) + "}")
	for _, tc := range []struct {
		tenant string
		body   []byte
		delta  time.Duration
		want   bool
	}{
		{cfg.AdminTenantID, body, 0, true}, {"other", body, 0, false}, {cfg.AdminTenantID, []byte("altered"), 0, false}, {cfg.AdminTenantID, body, -time.Minute, false},
	} {
		sig := audience.Sign(cfg.AudienceKey, tc.tenant, tc.body, time.Now().Add(tc.delta))
		if trustedSegments(cfg, body, user, sig)["demo-readers"] != tc.want {
			t.Fatal(tc)
		}
	}
	if trustedSegments(cfg, body, user, "") != nil {
		t.Fatal("unsigned segments accepted")
	}
}

func TestAudienceThroughBidRoute(t *testing.T) {
	cfg := &config.Config{AudienceKey: strings.Repeat("s", 32), AdminTenantID: tenant, Environment: "development", ShadowPath: shadowPath, ShadowDigest: shadowDigest, BidTimeout: time.Second}
	server := NewServer(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	m := &snapshot.Manifest{Version: "audience-wire", Campaigns: map[string]domain.Campaign{"camp": {ID: "camp", Active: true, LineItemIDs: []string{"context", "audience"}}},
		LineItems: map[string]domain.LineItem{}, Creatives: map[string]domain.Creative{"ad": {ID: "ad", Active: true, AssetMeta: domain.AssetMeta{Host: "example.com", MIMEType: "image/png", SizeKB: 2, Hash: "hash", AssetRef: "ref"}}}}
	allocator := lease.NewBudgetAllocator()
	for _, id := range []string{"context", "audience"} {
		item := domain.LineItem{ID: id, CampaignID: "camp", Active: true, BidCPMMicros: 1000000, CreativeIDs: []string{"ad"}, Currency: "USD"}
		if id == "audience" {
			item.IncludeSegments = []string{"demo-readers"}
			item.ExcludeSegments = []string{"blocked"}
			item.BidCPMMicros = 2000000
		}
		m.LineItems[id] = item
		for _, scope := range []string{"daily", "lifetime"} {
			key := id + ":" + scope
			if err := allocator.InstallLease(key, key, 100000, time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := snapshot.Register(m); err != nil {
		t.Fatal(err)
	}
	server.SetDecisioner(decision.FixtureDecisioner{ManifestVersion: m.Version, Reserver: allocator, Whitelist: []domain.WhiteListEntry{{Host: "example.com", MIME: "image/png"}}})
	const member = `{"id":"demo-readers"}`
	for i, tc := range []struct {
		segments string
		signed   bool
		want     string
	}{
		{member, true, "audience"}, {member, false, "context"}, {member + `,{"id":"blocked"}`, true, "context"}, {"", true, "context"},
	} {
		body := fmt.Sprintf(`{"id":"req-%d","cur":["USD"],"imp":[{"id":"1","tagid":"00000000000000000000000000000001","banner":{"w":728,"h":90}}],"user":{"data":[{"id":"openads-dmp","segment":[%s]}]}}`, i, tc.segments)
		req := httptest.NewRequestWithContext(t.Context(), "POST", "/openrtb2/bid", strings.NewReader(body))
		if tc.signed {
			req.Header.Set(audience.Header, audience.Sign(cfg.AudienceKey, cfg.AdminTenantID, []byte(body), time.Now()))
		}
		w := httptest.NewRecorder()
		server.Handler().ServeHTTP(w, req)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"adid":"`+tc.want+`"`) {
			t.Fatalf("case %d: %d %s", i, w.Code, w.Body.String())
		}
	}

	for item, want := range map[string]domain.Micros{"audience": 98000, "context": 97000} {
		for _, scope := range []string{"daily", "lifetime"} {
			if got := allocator.Available(item+":"+scope, time.Now()); got != want {
				t.Fatalf("%s %s: got %d, want %d", item, scope, got, want)
			}
		}
	}
	metrics := httptest.NewRecorder()
	server.Metrics().Handler(metrics, nil)
	if !strings.Contains(metrics.Body.String(), "shadow_scored_total 4") {
		t.Fatal("missing shadow scores")
	}
}
