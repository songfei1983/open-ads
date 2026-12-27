package control

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
)

func adminCall(t *testing.T, h http.Handler, method, path string, input any, status int, output any) {
	t.Helper()
	var body bytes.Buffer
	if input != nil {
		if err := json.NewEncoder(&body).Encode(input); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequestWithContext(t.Context(), method, "/admin/v1/"+path, &body)
	req.Header.Set("Authorization", "Bearer test-admin")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s %s = %d, want %d: %s", method, path, w.Code, status, w.Body)
	}
	if output != nil {
		if err := json.Unmarshal(w.Body.Bytes(), output); err != nil {
			t.Fatal(err)
		}
	}
}

func TestManagementRequestBoundaries(t *testing.T) {
	for _, tc := range []struct {
		secret, auth, body string
		status             int
		code               string
	}{
		{"", "", "{}", 503, "dependency_unavailable"},
		{"test-admin", "", "{}", 401, "unauthenticated"},
		{"test-admin", "Bearer other", "{}", 401, "unauthenticated"},
		{"test-admin", "Bearer test-admin", `{"tenant_id":"other"}`, 400, "invalid_request"},
		{"test-admin", "Bearer test-admin", "{} {}", 400, "invalid_request"},
		{"test-admin", "Bearer test-admin", strings.Repeat(" ", 1<<20) + "{}", 413, "invalid_request"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), "POST", "/admin/v1/advertisers", strings.NewReader(tc.body))
		req.Header.Set("Authorization", tc.auth)
		NewHandler(nil, tc.secret).ServeHTTP(w, req)
		var result struct{ Code string }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != tc.status || result.Code != tc.code || strings.Contains(w.Body.String(), "test-admin") {
			t.Errorf("response %d %s, want %d %s", w.Code, w.Body, tc.status, tc.code)
		}
	}
}

func TestLineItemDraftConstraints(t *testing.T) {
	const id = "018f7a3b2c9d7e1fa3b4c5d6e7f89010"
	now := time.Now()
	for name, change := range map[string]func(*LineItem){
		"missing campaign":   func(i *LineItem) { i.CampaignID = "" },
		"status":             func(i *LineItem) { i.Status = "pending" },
		"bid":                func(i *LineItem) { i.BidCPMMicros = 0 },
		"daily":              func(i *LineItem) { i.DailyBudgetMicros = -1 },
		"lifetime":           func(i *LineItem) { i.LifetimeBudgetMicros = 0 },
		"currency":           func(i *LineItem) { i.Currency = "US1" },
		"empty period":       func(i *LineItem) { i.StartsAt = &now; i.EndsAt = &now },
		"missing creative":   func(i *LineItem) { i.CreativeIDs = nil },
		"invalid creative":   func(i *LineItem) { i.CreativeIDs = []string{"bad"} },
		"duplicate creative": func(i *LineItem) { i.CreativeIDs = []string{id, id} },
	} {
		draft := LineItem{CampaignID: id, Status: "active", BidCPMMicros: 1, Currency: "USD", DailyBudgetMicros: 1, LifetimeBudgetMicros: 1, CreativeIDs: []string{id}}
		if err := draft.Validate(); err != nil {
			t.Fatal(err)
		}
		change(&draft)
		if err := draft.Validate(); !errors.Is(err, ErrInvalidConfiguration) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func controlStore(t *testing.T) *SQLStore {
	t.Helper()
	dsn := os.Getenv("DSP_MARIADB_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated MariaDB")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	tenant, err := domain.NewUUIDv7()
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSQLStore(db, tenant)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(t.Context(), "INSERT INTO tenant (tenant_id,display_name,status,default_currency,created_at,updated_at,version) VALUES (?, 'contract', 'active','USD',UTC_TIMESTAMP(),UTC_TIMESTAMP(),1)", s.tenantID)
	if err != nil {
		t.Fatal(err)
	}
	files, err := assets.NewFileStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := files.Close(); err != nil {
			t.Error(err)
		}
	})
	s.SetAssetStore(files)
	return s
}

func uploadBanner(t *testing.T, h http.Handler) assets.Metadata {
	t.Helper()
	var body bytes.Buffer
	m := multipart.NewWriter(&body)
	part, err := m.CreateFormFile("file", "banner.png")
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(part, image.NewRGBA(image.Rect(0, 0, 300, 250))); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequestWithContext(t.Context(), "POST", "/admin/v1/creative-assets", &body)
	req.Header.Set("Authorization", "Bearer test-admin")
	req.Header.Set("Content-Type", m.FormDataContentType())
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	var meta assets.Metadata
	if err := json.Unmarshal(w.Body.Bytes(), &meta); err != nil || w.Code != 201 || meta.Width != 300 || meta.Height != 250 || meta.AssetRef == "" {
		t.Fatalf("upload = %d %s", w.Code, w.Body)
	}
	return meta
}

func publishDraft(t *testing.T, h http.Handler, path string, version uint64, status int) {
	t.Helper()
	var result map[string]string
	adminCall(t, h, "POST", path+"/publish", map[string]uint64{"version": version}, status, &result)
	if status == 202 && (result["config_version"] == "" || result["publish_status"] != "pending") {
		t.Fatalf("publish %s: %v", path, result)
	}
	if status == 409 && result["code"] != "version_conflict" {
		t.Fatalf("conflict %s: %v", path, result)
	}
}

func publishedCampaign(t *testing.T, h http.Handler) Campaign {
	t.Helper()
	var a Advertiser
	adminCall(t, h, "POST", "advertisers", Advertiser{Status: "paused", DefaultCurrency: "USD"}, 201, &a)
	adminCall(t, h, "POST", "advertisers", a, 409, nil)
	end := time.Now().UTC().Add(24 * time.Hour)
	var c Campaign
	adminCall(t, h, "POST", "campaigns", Campaign{EndsAt: &end, AdvertiserID: a.ID, Status: "active", StartsAt: time.Now().UTC().Add(-time.Hour)}, 201, &c)
	path := "campaigns/" + c.ID
	publishDraft(t, h, path, 1, 422)
	a.Status = "active"
	stale := a
	adminCall(t, h, "PUT", "advertisers/"+a.ID, a, 200, &a)
	adminCall(t, h, "PUT", "advertisers/"+a.ID, stale, 409, nil)
	var advertisers []Advertiser
	adminCall(t, h, "GET", "advertisers", nil, 200, &advertisers)
	if len(advertisers) != 1 || advertisers[0].Status != "active" || advertisers[0].Version != 2 {
		t.Fatalf("advertisers: %+v", advertisers)
	}
	adminCall(t, h, "PUT", path, c, 200, &c)
	publishDraft(t, h, path, 1, 409)
	publishDraft(t, h, path, 2, 202)
	var campaigns []Campaign
	adminCall(t, h, "GET", "campaigns", nil, 200, &campaigns)
	if len(campaigns) != 1 || campaigns[0].ID != c.ID || campaigns[0].ConfigVersion == "" {
		t.Fatalf("campaigns: %+v", campaigns)
	}
	return c
}

func TestPublishedProjectionSurvivesStaleDraft(t *testing.T) {
	s := controlStore(t)
	h := NewHandler(s, "test-admin")
	c := publishedCampaign(t, h)
	meta := uploadBanner(t, h)
	input := CreativeInput{Status: "active", AssetRef: meta.AssetRef, LandingURL: "https://ads.example.test/landing"}
	var ad Creative
	adminCall(t, h, "POST", "creatives", input, 201, &ad)
	input.Version = ad.Version
	adminCall(t, h, "PUT", "creatives/"+ad.ID, input, 200, &ad)
	adminCall(t, h, "PUT", "creatives/"+ad.ID, input, 409, nil)
	var creatives []Creative
	adminCall(t, h, "GET", "creatives", nil, 200, &creatives)
	if len(creatives) != 1 || creatives[0].AssetSHA256 != meta.SHA256 || creatives[0].Width != 300 {
		t.Fatalf("creative metadata: %+v", creatives)
	}
	draft := LineItem{StartsAt: &c.StartsAt, EndsAt: c.EndsAt, Targeting: Targeting{SiteDomains: []string{"example.test"}, PagePathPrefixes: []string{"/news"}, BannerSizes: []BannerSize{{Width: 300, Height: 250}}}, CampaignID: c.ID, Status: "active", BidCPMMicros: 4200, Currency: "USD", DailyBudgetMicros: 100000, LifetimeBudgetMicros: 200000, CreativeIDs: []string{ad.ID}}
	var line LineItem
	adminCall(t, h, "POST", "line-items", draft, 201, &line)
	path := "line-items/" + line.ID
	publishDraft(t, h, path, 1, 422)
	publishDraft(t, h, "creatives/"+ad.ID, 2, 202)
	publishDraft(t, h, path, 1, 202)
	stale := line
	line.BidCPMMicros = 7000
	adminCall(t, h, "PUT", path, line, 200, &line)
	adminCall(t, h, "PUT", path, stale, 409, nil)
	publishDraft(t, h, path, 1, 409)
	var lines []LineItem
	adminCall(t, h, "GET", "line-items", nil, 200, &lines)
	if len(lines) != 1 || lines[0].BidCPMMicros != 7000 || len(lines[0].CreativeIDs) != 1 || lines[0].CreativeIDs[0] != ad.ID {
		t.Fatalf("draft: %+v", lines)
	}
	manifest, err := s.LoadPublishedManifest(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got := manifest.LineItems[line.ID]; got.BidCPMMicros != 4200 || got.SiteDomain != "example.test" || got.SitePage != "/news" || got.BannerWidth != 300 || got.EndsAt == nil {
		t.Fatalf("draft leaked into serving manifest: %+v", manifest.LineItems)
	}
	checkPublishedAccounts(t, s, h, line.ID, ad.ID)
	checkManifestDelivery(t, s)
}

func checkManifestDelivery(t *testing.T, s *SQLStore) {
	t.Helper()
	ctx := t.Context()
	status, err := s.GetStatus(ctx, "")
	if err != nil || status.OutboxPendingCount != 3 {
		t.Fatalf("pending before delivery: %+v %v", status, err)
	}
	if ok, err := s.PublishPending(ctx, &valkey.Client{}); err == nil || ok {
		t.Fatalf("unconfigured publish = %t %v", ok, err)
	}
	status, err = s.GetStatus(ctx, "")
	if err != nil || status.OutboxPendingCount != 3 {
		t.Fatalf("publication lost on failure: %+v %v", status, err)
	}
	if os.Getenv("DSP_VALKEY_TEST_ADDR") == "" {
		t.Skip("requires isolated Valkey")
	}
	client := &valkey.Client{Address: os.Getenv("DSP_VALKEY_TEST_ADDR"), Username: os.Getenv("DSP_VALKEY_TEST_USER"), Password: os.Getenv("DSP_VALKEY_TEST_PASSWORD")}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := s.db.ExecContext(ctx, "UPDATE dsp_config_outbox SET next_attempt_at=NULL WHERE tenant_id=?", s.tenantID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if ok, err := s.PublishPending(ctx, client); err != nil || !ok {
			t.Fatalf("reconcile = %t %v", ok, err)
		}
	}
	checkAcknowledgedEvents(t, s)
}
func checkAcknowledgedEvents(t *testing.T, s *SQLStore) {
	t.Helper()
	ctx := t.Context()
	var delivered int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM dsp_config_outbox WHERE tenant_id=? AND published_at IS NOT NULL AND last_error_sanitized IS NULL", s.tenantID).Scan(&delivered); err != nil || delivered != 3 {
		t.Fatalf("acknowledged events = %d, %v", delivered, err)
	}
	status, err := s.GetStatus(ctx, "")
	if err != nil || status.OutboxPendingCount != 0 {
		t.Fatalf("pending after delivery: %+v %v", status, err)
	}
}

func TestManagementCancellation(t *testing.T) {
	db, err := sql.Open("mysql", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	s, err := NewSQLStore(db, strings.Repeat("a", 32))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, campaigns := s.ListCampaigns(ctx)
	_, advertisers := s.ListAdvertisers(ctx)
	_, lines := s.ListLineItems(ctx)
	_, creatives := s.ListCreatives(ctx)
	_, budgets := s.ListBudgets(ctx)
	_, quarantine := s.ListQuarantine(ctx)
	_, manifest := s.LoadPublishedManifest(ctx)
	_, publish := s.PublishPending(ctx, nil)
	for name, err := range map[string]error{"campaigns": campaigns, "advertisers": advertisers, "lines": lines, "creatives": creatives, "budgets": budgets, "quarantine": quarantine, "manifest": manifest, "publish": publish} {
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func checkPublishedAccounts(t *testing.T, s *SQLStore, h http.Handler, lineID, creativeID string) {
	t.Helper()
	var budgets []BudgetSummary
	adminCall(t, h, "GET", "budgets", nil, 200, &budgets)
	if len(budgets) != 2 {
		t.Fatalf("budget accounts: %+v", budgets)
	}
	limits := map[string]int64{"daily": 100000, "lifetime": 200000}
	for _, b := range budgets {
		if b.LineItemID != lineID || b.AvailableMicros != limits[b.BudgetScope] || b.Currency != "USD" {
			t.Errorf("budget = %+v", b)
		}
		delete(limits, b.BudgetScope)
	}
	if len(limits) != 0 {
		t.Errorf("missing budgets: %v", limits)
	}
	var status ConfigStatus
	adminCall(t, h, "GET", "status", nil, 200, &status)
	if status.OutboxPendingCount != 3 || status.ManifestVersion == 0 {
		t.Fatalf("status: %+v", status)
	}
	body, err := (&handler{store: s}).registryBody(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var registry creativeRegistryPayload
	if err := json.Unmarshal(body, &registry); err != nil || len(registry.Creatives) != 1 || registry.Creatives[0].CreativeID != creativeID || registry.Creatives[0].MIMEType != "image/png" {
		t.Fatalf("published registry = %+v %v", registry, err)
	}
}

func TestRejectedDraftRequests(t *testing.T) {
	h := NewHandler(&SQLStore{}, "test-admin")
	id := strings.Repeat("a", 32)
	for _, path := range []string{"advertisers", "campaigns", "creatives", "line-items"} {
		adminCall(t, h, "POST", path, map[string]string{"tenant_id": id}, 400, nil)
		adminCall(t, h, "PUT", path+"/"+id, map[string]string{"tenant_id": id}, 400, nil)
		adminCall(t, h, "POST", path, struct{}{}, 422, nil)
		adminCall(t, h, "PUT", path+"/"+id, struct{}{}, 422, nil)
		adminCall(t, h, "PUT", path+"/"+id, map[string]int{"version": 1}, 422, nil)
		if path != "advertisers" {
			adminCall(t, h, "POST", path+"/"+id+"/publish", struct{}{}, 422, nil)
			adminCall(t, h, "POST", path+"/"+id+"/publish", map[string]int{"extra": 1}, 400, nil)
		}
	}
	adminCall(t, h, "POST", "advertisers", Advertiser{Status: "active", DefaultCurrency: "usd"}, 422, nil)
	adminCall(t, h, "POST", "quarantine/bad/resolve", nil, 422, nil)
	adminCall(t, h, "POST", "ssp/creative-registry/sync", nil, 503, nil)
	adminCall(t, h, "POST", "creative-assets", nil, 400, nil)
}

func TestCreativeTrustBoundaries(t *testing.T) {
	base := Creative{Status: "active", Format: "image/png", AssetRef: "asset", AssetSHA256: strings.Repeat("a", 64), Width: 1, Height: 10000, LandingURL: "https://example.test"}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Creative){
		"unsupported status": func(c *Creative) { c.Status = "draft" },
		"active content":     func(c *Creative) { c.Format = "image/svg+xml" },
		"missing asset":      func(c *Creative) { c.AssetRef = " " },
		"uppercase digest":   func(c *Creative) { c.AssetSHA256 = strings.Repeat("A", 64) },
		"oversized":          func(c *Creative) { c.Width = 10001 },
		"credentials":        func(c *Creative) { c.LandingURL = "https://user:password@example.test/" },
	} {
		c := base
		change(&c)
		if err := c.Validate(); !errors.Is(err, ErrInvalidConfiguration) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := (CreativeInput{Status: "active", AssetRef: "../file", LandingURL: base.LandingURL}).Validate(); !errors.Is(err, ErrInvalidConfiguration) {
		t.Fatalf("noncanonical asset: %v", err)
	}
}

func TestStorageErrorsDoNotExposeSecrets(t *testing.T) {
	for _, tc := range []struct {
		cause  error
		status int
		code   string
	}{
		{assets.ErrAssetTampered, 503, "asset_tampered_detected"},
		{assets.ErrInvalidAssetRef, 400, "invalid_request"},
		{assets.ErrInvalidImage, 422, "invalid_image"},
		{assets.ErrHashMismatch, 422, "asset_hash_mismatch"},
		{assets.ErrDimensionsExceeded, 422, "asset_dimensions_exceeded"},
		{assets.ErrUnsupportedMIME, 422, "unsupported_mime_type"},
		{assets.ErrTooLarge, 422, "asset_too_large"},
		{assets.ErrAssetNotFound, 404, "asset_not_found"},
		{ErrUnsupportedTargeting, 422, "unsupported_targeting"},
		{domain.ErrInvalidUUID, 400, "invalid_request"},
		{context.DeadlineExceeded, 500, "internal_error"},
	} {
		w := httptest.NewRecorder()
		w.Header().Set("X-Request-ID", "req-1")
		(&handler{}).writeError(w, errors.Join(errors.New("sensitive-storage-details"), tc.cause))
		var result map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result["request_id"] != "req-1" || result["code"] != tc.code || w.Code != tc.status || strings.Contains(w.Body.String(), "sensitive-storage-details") {
			t.Errorf("%v: %d %s", tc.cause, w.Code, w.Body)
		}
	}
}
