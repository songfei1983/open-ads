package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
)

func TestCanceledDraftMutations(t *testing.T) {
	db, err := sql.Open("mysql", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	id := strings.Repeat("a", 32)
	s, err := NewSQLStore(db, id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a := Advertiser{Status: "active", DefaultCurrency: "USD", Version: 1}
	c := Campaign{Status: "active", AdvertiserID: id, StartsAt: time.Now(), Version: 1}
	l := LineItem{Status: "active", CampaignID: id, CreativeIDs: []string{id}, Currency: "USD", BidCPMMicros: 1, DailyBudgetMicros: 1, LifetimeBudgetMicros: 1, Version: 1}
	ad := CreativeInput{Status: "active", AssetRef: "as:" + id + ":" + strings.Repeat("a", 64), LandingURL: "https://example.test/", Version: 1}
	_, ca := s.CreateAdvertiser(ctx, a)
	_, ua := s.UpdateAdvertiser(ctx, id, a)
	_, cc := s.CreateCampaign(ctx, c)
	_, uc := s.UpdateCampaign(ctx, id, c)
	_, cl := s.CreateLineItem(ctx, l)
	_, ul := s.UpdateLineItem(ctx, id, l)
	_, cr := s.CreateCreative(ctx, ad)
	_, ur := s.UpdateCreative(ctx, id, ad)
	_, pub := s.Publish(ctx, "campaign", id, 1)
	_, list := s.ListPublishedCreatives(ctx)
	_, video := s.VideoCreatives(ctx)
	for op, err := range map[string]error{"create advertiser": ca, "update advertiser": ua, "create campaign": cc, "update campaign": uc, "create line": cl, "update line": ul, "create creative": cr, "update creative": ur, "publish": pub, "registry": list, "video": video, "refresh": s.RefreshPublished(ctx), "resolve": s.ResolveQuarantine(ctx, id, "")} {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s did not preserve cancellation: %v", op, err)
		}
	}
}

func TestMalformedDraftReferences(t *testing.T) {
	s := &SQLStore{}
	h := NewHandler(s, "test-admin")
	id := strings.Repeat("a", 32)
	inputs := map[string]any{
		"advertisers": Advertiser{ID: "bad", Status: "active", DefaultCurrency: "USD", Version: 1},
		"campaigns":   Campaign{ID: "bad", Status: "active", AdvertiserID: id, StartsAt: time.Now(), Version: 1},
		"line-items":  LineItem{ID: "bad", Status: "active", CampaignID: id, CreativeIDs: []string{id}, Currency: "USD", BidCPMMicros: 1, DailyBudgetMicros: 1, LifetimeBudgetMicros: 1, Version: 1},
		"creatives":   CreativeInput{ID: "bad", Status: "active", AssetRef: "as:" + id + ":" + strings.Repeat("a", 64), LandingURL: "https://example.test/", Version: 1},
	}
	for path, input := range inputs {
		adminCall(t, h, "PUT", path+"/bad", input, 400, nil)
		adminCall(t, h, "POST", path, input, 422, nil)
	}
	if _, err := s.Publish(t.Context(), "advertiser", id, 1); !errors.Is(err, ErrInvalidConfiguration) {
		t.Errorf("unsupported publication: %v", err)
	}
	for _, target := range []Targeting{
		{SiteDomains: []string{"http://example.test"}},
		{SiteDomains: []string{"user@host"}},
		{PagePathPrefixes: []string{"/a?b"}},
		{BannerSizes: []BannerSize{{Width: 10001, Height: 1}}},
	} {
		if err := target.Validate(); !errors.Is(err, ErrInvalidConfiguration) {
			t.Errorf("accepted targeting %+v", target)
		}
	}
}

func TestUploadRejectsAmbiguousFields(t *testing.T) {
	for _, tc := range []struct {
		file   string
		fields []string
		status int
	}{
		{"other", nil, 400}, {"file", []string{"expected_sha256", "expected_sha256"}, 400}, {"file", []string{"tenant_id"}, 400},
	} {
		var body bytes.Buffer
		m := multipart.NewWriter(&body)
		if _, err := m.CreateFormFile(tc.file, "asset.png"); err != nil {
			t.Fatal(err)
		}
		for _, field := range tc.fields {
			if err := m.WriteField(field, "bad"); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequestWithContext(t.Context(), "POST", "/admin/v1/creative-assets", &body)
		req.Header.Set("Content-Type", m.FormDataContentType())
		req.Header.Set("Authorization", "Bearer test-admin")
		w := httptest.NewRecorder()
		NewHandler(nil, "test-admin").ServeHTTP(w, req)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), "invalid_request") {
			t.Errorf("form %+v: %d %s", tc, w.Code, w.Body)
		}
	}
}

func TestUnregisteredAssetAndRejectedLinks(t *testing.T) {
	s := controlStore(t)
	h := NewHandler(s, "test-admin")
	id := hex.EncodeToString(s.tenantID)
	ref := "as:" + id + ":" + strings.Repeat("a", 64)
	adminCall(t, h, "POST", "creatives", CreativeInput{AssetRef: ref, Status: "active", LandingURL: "https://example.test"}, 404, nil)
	adminCall(t, h, "POST", "campaigns", Campaign{AdvertiserID: id, Status: "active", StartsAt: time.Now()}, 422, nil)
	adminCall(t, h, "PUT", "advertisers/"+id, Advertiser{Version: 1, Status: "active", DefaultCurrency: "USD"}, 404, nil)
	adminCall(t, h, "POST", "campaigns/"+id+"/publish", map[string]int{"version": 1}, 404, nil)
	if err := s.RefreshPublished(t.Context()); err == nil {
		t.Error("activated empty manifest")
	}
	var entries []Campaign
	adminCall(t, h, "GET", "campaigns", nil, 200, &entries)
	if len(entries) != 0 {
		t.Fatalf("orphaned campaigns: %+v", entries)
	}
}

func TestCorruptPublishedResourceRejected(t *testing.T) {
	for _, kind := range []string{"campaign", "line_item", "creative", "unknown"} {
		m := &snapshot.Manifest{}
		if err := addPublishedResource(m, kind, "id", []byte("{")); err == nil {
			t.Errorf("accepted corrupt %s", kind)
		}
	}
}
