package decision

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
)

func TestNoBidDecisioner(t *testing.T) {
	response, err := (NoBidDecisioner{}).Decide(t.Context(), Request{ID: "request-1", ImpressionCount: 1})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if response.RequestID != "request-1" || !response.NoBid || response.NoBidReason != 2 {
		t.Fatalf("unexpected response: %+v", response)
	}
}

func TestFixtureDecisionerTargeting(t *testing.T) {
	const version = "fixture-targeting-test-v1"
	manifest := &snapshot.Manifest{
		Version: version,
		Campaigns: map[string]domain.Campaign{
			"campaign-1": {ID: "campaign-1", Active: true, LineItemIDs: []string{"line-1"}},
		},
		LineItems: map[string]domain.LineItem{
			"line-1": {
				ID: "line-1", CampaignID: "campaign-1", Active: true,
				CreativeIDs: []string{"creative-1"}, SiteDomain: "example.com",
				SitePage: "https://example.com/news", BannerWidth: 300, BannerHeight: 250,
			},
		},
		Creatives: map[string]domain.Creative{
			"creative-1": {
				ID: "creative-1", Active: true,
				AssetMeta: domain.AssetMeta{MIMEType: "image/png", SizeKB: 20, Hash: "aaaa000000000000000000000000000000000000000000000000000000000000", Host: "assets.example.com", AssetRef: "as:00000000000000000000000000000001:aaaa000000000000000000000000000000000000000000000000000000000000", Width: 300, Height: 250, LandingURL: "https://assets.example.com/landing"},
			},
		},
	}
	if err := snapshot.Register(manifest); err != nil {
		t.Fatalf("register manifest: %v", err)
	}

	decisioner := FixtureDecisioner{
		ManifestVersion: version,
		Whitelist:       []domain.WhiteListEntry{{Host: "assets.example.com", MIME: "image/png"}},
	}
	base := Request{
		ID: "request-1", ImpressionCount: 1, SiteDomain: "EXAMPLE.COM.",
		SitePage: "https://example.com/news", BannerWidth: 300, BannerHeight: 250,
	}
	tests := []struct {
		name      string
		request   Request
		candidate bool
	}{
		{name: "exact targeting match", request: base, candidate: true},
		{name: "domain mismatch", request: func() Request { r := base; r.SiteDomain = "other.example"; return r }()},
		{name: "page mismatch", request: func() Request { r := base; r.SitePage += "/"; return r }()},
		{name: "banner mismatch", request: func() Request { r := base; r.BannerWidth = 320; return r }()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := decisioner.Decide(t.Context(), tt.request)
			if err != nil {
				t.Fatalf("Decide() error = %v", err)
			}
			if got.Candidate != tt.candidate {
				t.Fatalf("Candidate = %v, want %v", got.Candidate, tt.candidate)
			}
			if !got.NoBid {
				t.Fatal("candidate evaluation must remain no-bid before budget reservation")
			}
		})
	}
}

func TestFixtureDecisionerWithBudgetReservation(t *testing.T) {
	const version = "fixture-budget-test-v1"
	registerBudgetManifest(t, version)
	allocator := lease.NewBudgetAllocator()
	now := time.Now().UTC()
	// Install budget for daily and lifetime scopes
	if err := allocator.InstallLease("line-1:daily", "lease-daily-1", 5000, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := allocator.InstallLease("line-1:lifetime", "lease-life-1", 5000, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	key := make([]byte, 32)
	codec, err := lease.NewTokenCodec("v1", key)
	if err != nil {
		t.Fatal(err)
	}

	decisioner := FixtureDecisioner{
		ManifestVersion: version,
		Whitelist:       []domain.WhiteListEntry{{Host: "assets.example.com", MIME: "image/png"}},
		Reserver:        allocator,
		TokenCodec:      codec,
		BaseNoticeURL:   "https://dsp.test.example",
		TenantID:        "018f7a3b2c9d7e1fa3b4c5d6e7f89001",
	}

	req := Request{
		ID: "auction-req-1", ImpressionCount: 1, SiteDomain: "example.com",
		SitePage: "https://example.com/news", BannerWidth: 300, BannerHeight: 250,
		Currencies: []string{"USD"},
	}

	verifyFundedBid(t, decisioner, req, codec, now)
	verifyDepletedBid(t, decisioner, req)
	verifyBudgetScopes(t, decisioner, req, now)
	t.Run("concurrent daily exhaustion", func(t *testing.T) {
		verifyConcurrentExhaustion(t, decisioner, req, now)
	})
}

func TestAudience(t *testing.T) {
	item := domain.LineItem{IncludeSegments: []string{"readers", "writers"}, ExcludeSegments: []string{"blocked"}}
	for _, tc := range []struct {
		ids  []string
		want bool
	}{{nil, false}, {[]string{"writers"}, true}, {[]string{"other"}, false}, {[]string{"readers", "blocked"}, false}} {
		segments := map[string]bool{}
		for _, id := range tc.ids {
			segments[id] = true
		}
		if matchesAudience(item, segments) != tc.want {
			t.Fatal(tc)
		}
	}
	item.IncludeSegments = nil
	if matchesAudience(item, nil) || !matchesAudience(item, map[string]bool{"readers": true}) {
		t.Fatal("exclusion-only audience mismatch")
	}
	if !matchesAudience(domain.LineItem{}, nil) {
		t.Fatal("anonymous contextual ad blocked")
	}
}

func verifyFundedBid(t *testing.T, decisioner FixtureDecisioner, req Request, codec *lease.TokenCodec, now time.Time) {
	t.Helper()
	// 1. With sufficient budget -> valid bid response
	resp, err := decisioner.Decide(t.Context(), req)
	if err != nil {
		t.Fatalf("Decide() error = %v", err)
	}
	if resp.NoBid {
		t.Fatalf("expected valid bid, got no-bid reason %d", resp.NoBidReason)
	}
	if resp.Price != 2.50 {
		t.Fatalf("expected price 2.50, got %f", resp.Price)
	}
	if resp.BidID == "" || resp.ReservationID == "" || resp.ReservationToken == "" {
		t.Fatalf("missing bid/reservation fields: %+v", resp)
	}
	if resp.WinNoticeURL == "" || resp.BillableNoticeURL == "" || resp.LossNoticeURL == "" {
		t.Fatalf("missing notice URLs: %+v", resp)
	}

	// Verify the sealed token can be opened
	claims, err := codec.Open(resp.ReservationToken, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("open reservation token error = %v", err)
	}
	if claims.ReservationID != resp.ReservationID || claims.BidID != resp.BidID || claims.ReservedMicros != 2500 {
		t.Fatalf("claims mismatch: %+v", claims)
	}
}

func verifyDepletedBid(t *testing.T, decisioner FixtureDecisioner, req Request) {
	t.Helper()
	// 2. Deplete budget until insufficient -> fail-closed no-bid
	// Available was 5000 - 2500 = 2500. One more reservation will leave 0.
	_, err := decisioner.Decide(t.Context(), req)
	if err != nil {
		t.Fatalf("second Decide() error = %v", err)
	}

	// Third reservation must fail due to insufficient budget
	resp3, err := decisioner.Decide(t.Context(), req)
	if err != nil {
		t.Fatalf("third Decide() error = %v", err)
	}
	if !resp3.NoBid || resp3.NoBidReason != 2 {
		t.Fatalf("expected no-bid when budget exhausted, got %+v", resp3)
	}
	if !resp3.Candidate {
		t.Fatal("expected candidate to still be recognized even when budget unavailable")
	}
}

func verifyBudgetScopes(t *testing.T, decisioner FixtureDecisioner, req Request, now time.Time) {
	t.Helper()
	for _, tc := range []struct {
		name            string
		daily, lifetime int64
	}{
		{name: "daily exhausted first", daily: 2500, lifetime: 25_000},
		{name: "lifetime exhausted first", daily: 25_000, lifetime: 2500},
		{name: "daily lease missing", daily: 0, lifetime: 25_000},
		{name: "lifetime lease missing", daily: 25_000, lifetime: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			budget := lease.NewBudgetAllocator()
			for scope, amount := range map[string]int64{"daily": tc.daily, "lifetime": tc.lifetime} {
				if amount > 0 {
					if err := budget.InstallLease("line-1:"+scope, "lease-"+scope, domain.Micros(amount), now.Add(time.Hour)); err != nil {
						t.Fatal(err)
					}
				}
			}
			bidder := decisioner
			bidder.Reserver = budget
			first, err := bidder.Decide(t.Context(), req)
			if err != nil {
				t.Fatal(err)
			}
			if first.NoBid != (tc.daily == 0 || tc.lifetime == 0) {
				t.Fatalf("first response NoBid = %v", first.NoBid)
			}
			beforeDaily, beforeLifetime := budget.Available("line-1:daily", now), budget.Available("line-1:lifetime", now)
			second, err := bidder.Decide(t.Context(), req)
			if err != nil || !second.NoBid {
				t.Fatalf("missing or exhausted scope allowed a bid: NoBid=%v, error=%v", second.NoBid, err)
			}
			if budget.Available("line-1:daily", now) != beforeDaily || budget.Available("line-1:lifetime", now) != beforeLifetime {
				t.Fatal("rejected reservation changed budget")
			}
		})
	}
}

func registerBudgetManifest(t *testing.T, version string) {
	t.Helper()
	manifest := &snapshot.Manifest{
		Version: version,
		Campaigns: map[string]domain.Campaign{
			"campaign-1": {ID: "campaign-1", Active: true, LineItemIDs: []string{"line-1"}},
		},
		LineItems: map[string]domain.LineItem{
			"line-1": {
				ID: "line-1", CampaignID: "campaign-1", Active: true,
				CreativeIDs: []string{"creative-1"}, SiteDomain: "example.com",
				SitePage: "https://example.com/news", BannerWidth: 300, BannerHeight: 250,
				BidCPMMicros: 2_500_000, Currency: "USD",
			},
		},
		Creatives: map[string]domain.Creative{
			"creative-1": {
				ID: "creative-1", Active: true,
				AssetMeta: domain.AssetMeta{MIMEType: "image/png", SizeKB: 20, Hash: "aaaa000000000000000000000000000000000000000000000000000000000000", Host: "assets.example.com", AssetRef: "as:00000000000000000000000000000001:aaaa000000000000000000000000000000000000000000000000000000000000", Width: 300, Height: 250, LandingURL: "https://assets.example.com/landing"},
			},
		},
	}
	if err := snapshot.Register(manifest); err != nil {
		t.Fatalf("register manifest: %v", err)
	}
}

func verifyConcurrentExhaustion(t *testing.T, decisioner FixtureDecisioner, req Request, now time.Time) {
	t.Helper()
	budget := lease.NewBudgetAllocator()
	for scope, amount := range map[string]domain.Micros{"daily": 2500, "lifetime": 250_000} {
		if err := budget.InstallLease("line-1:"+scope, "lease-"+scope, amount, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	bidder := decisioner
	bidder.Reserver = budget
	var bids atomic.Int32
	var workers sync.WaitGroup
	for range 32 {
		workers.Go(func() {
			response, err := bidder.Decide(t.Context(), req)
			if err != nil {
				t.Error(err)
			} else if !response.NoBid {
				bids.Add(1)
			}
		})
	}
	workers.Wait()
	if bids.Load() != 1 || budget.Available("line-1:lifetime", now) != 247_500 {
		t.Fatalf("bids=%d, lifetime=%d", bids.Load(), budget.Available("line-1:lifetime", now))
	}
}
