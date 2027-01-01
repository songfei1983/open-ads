//go:build targetinglive

package control

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	adapter "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
	"github.com/songfei1983/open-ads/identity/requestauth"
)

func previewDraft(t *testing.T) (*SQLStore, http.Handler, LineItem) {
	t.Helper()
	s := controlStore(t)
	ctx := t.Context()
	_, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS synthetic_preview_approval (
tenant BINARY(16), line_id BINARY(16), generation BIGINT UNSIGNED, digest BINARY(32) NOT NULL,
withdrawn BOOLEAN NOT NULL DEFAULT FALSE, PRIMARY KEY(tenant,line_id,generation)) ENGINE=InnoDB`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS synthetic_preview_rollout (
tenant BINARY(16), manifest_clock BIGINT UNSIGNED, edition BINARY(32) NOT NULL,
capability VARBINARY(48) NOT NULL, paused BOOLEAN NOT NULL, PRIMARY KEY(tenant,manifest_clock)) ENGINE=InnoDB`)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(s, "test-admin")
	c := publishedCampaign(t, h)
	meta := uploadBanner(t, h)
	var ad Creative
	adminCall(t, h, "POST", "creatives", CreativeInput{Status: "active", AssetRef: meta.AssetRef, LandingURL: "https://ads.example.test/landing"}, 201, &ad)
	publishDraft(t, h, "creatives/"+ad.ID, 1, 202)
	draft := LineItem{StartsAt: &c.StartsAt, EndsAt: c.EndsAt, Targeting: Targeting{BannerSizes: []BannerSize{{Width: 300, Height: 250}}}, CampaignID: c.ID, Status: "active", BidCPMMicros: 4200, Currency: "USD", DailyBudgetMicros: 100000, LifetimeBudgetMicros: 200000, CreativeIDs: []string{ad.ID}}
	var line LineItem
	adminCall(t, h, "POST", "line-items", draft, 201, &line)
	return s, h, line
}

func TestPublishedTargetPreview(t *testing.T) {
	s, h, line := previewDraft(t)
	ctx := t.Context()
	var err error
	path := "line-items/" + line.ID
	if _, err = s.previewStamp(ctx, line.ID); err == nil {
		t.Fatal("draft")
	}
	publishDraft(t, h, path, 1, 202)
	a, err := s.previewStamp(ctx, line.ID)
	if err != nil {
		t.Fatal(err)
	}
	japan := []byte(`{"version":1,"include.country":["JP"],"include.region":["JP-13"],"include.os":["ios"],"include.version":["ios/17.1"],"include.device":["mobile"],"include.language":["en"],"include.carrier":["test-a"]}`)
	raw := []byte(`{"version":1,"include.country":["US"],"include.region":["US-CA"],"include.os":["ios"],"include.version":["ios/17.1"],"include.device":["mobile"],"include.language":["en"],"include.carrier":["test-a"]}`)
	rejectDrift(t, s, a, raw)
	p, err := s.approvePreview(ctx, a, raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.approvePreview(ctx, a, japan); err == nil {
		t.Fatal("overwrite")
	}
	if same, e := s.approvePreview(ctx, a, raw); e != nil || same.key != p.key {
		t.Fatal("exact replay", e)
	}
	readyPreview(t, s, p)
	send := signedPreview(t, s, p, "USD", false)
	send(200, true)
	signedPreview(t, s, p, "EUR", false)(200, false)
	signedPreview(t, s, p, "USD", true)(403, false)
	line.BidCPMMicros++
	adminCall(t, h, "PUT", path, line, 200, &line)
	send(403, false)
	publishDraft(t, h, path, 2, 202)
	send(403, false)
	if _, err = s.approvePreview(ctx, a, raw); err == nil {
		t.Fatal("stale")
	}
	b, err := s.previewStamp(ctx, line.ID)
	if err != nil || b.Revision != 2 || b.Generation <= a.Generation {
		t.Fatal(b, err)
	}
	next, err := s.approvePreview(ctx, b, japan)
	if err != nil {
		t.Fatal(err)
	}
	readyPreview(t, s, next)
	check := signedPreview(t, s, next, "USD", false)
	check(200, false)
	if err = s.withdrawPreview(ctx, next); err != nil {
		t.Fatal(err)
	}
	check(403, false)
	if _, err = s.approvePreview(ctx, b, japan); err == nil {
		t.Fatal("revived")
	}
}

func signedPreview(t *testing.T, s *SQLStore, p *approvedPreview, currency string, wrong bool) func(int, bool) {
	t.Helper()
	return sendPreview(t, s, p, currency, wrong, "USA", nil)
}
func sendPreview(t *testing.T, s *SQLStore, p *approvedPreview, currency string, wrong bool, country string, audit adapter.PreviewAudit) func(int, bool) {
	t.Helper()
	const secret = "seat-a-secret-0123456789abcdefghijklmnopqrstuvwxyz"
	var opportunity tg.ID
	rand.Read(opportunity[:])
	body := `{"id":"` + hex.EncodeToString(opportunity[:]) + `","cur":["` + currency + `"],"imp":[{"id":"1","banner":{"w":300,"h":250}}],"device":{"devicetype":4,"os":"iOS","osv":"17.1","language":"en","carrier":"test-a","geo":{"country":"` + country + `","region":"CA"}}}`
	server := adapter.NewServer(&config.Config{ServiceName: "dsp", BidTimeout: time.Second, InboundSignatureTTL: time.Minute, InboundSeats: []config.InboundSeat{{SeatID: "a", APIKey: secret}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	now := time.Now().UTC()
	grant := adapter.ContextGrant{Edition: p.key, Opportunity: opportunity, Digest: sha256.Sum256([]byte(body)), Seat: "a", From: now.Add(-time.Minute), Until: now.Add(time.Minute), Fields: "carrier,country,device,language,os,region,version"}
	if wrong {
		grant.Opportunity[0]++
	}
	var hits, observed atomic.Int32
	ts := httptest.NewServer(server.AuditPreview(p.key, p.book, func() *adapter.ContextGrant {
		if !s.previewCurrent(t.Context(), p) {
			return nil
		}
		return &grant
	}, func(r decision.Request, q tg.Query, snap tg.Snapshot, result decision.PreviewResult) {
		observed.Add(1)
		if audit != nil {
			audit(r, q, snap, result)
		}
		if result.Winner.Candidate {
			hits.Add(1)
		}
	}))
	t.Cleanup(ts.Close)
	return func(code int, want bool) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "POST", ts.URL+"/openrtb2/bid", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(requestauth.HeaderSeatID, "a")
		if err = requestauth.SignRequest(req, []byte(body), []byte(secret), time.Now()); err != nil {
			t.Fatal(err)
		}
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		assertPreviewOutput(t, resp, opportunity, code, observed.Swap(0))
		got := hits.Swap(0)
		if resp.StatusCode != code || (got == 1) != want {
			t.Fatalf("status=%d hits=%d", resp.StatusCode, got)
		}
	}
}

func rejectDrift(t *testing.T, s *SQLStore, a previewStamp, raw []byte) {
	t.Helper()
	ctx := t.Context()
	var err error
	if _, err = s.previewStamp(ctx, "bad"); err == nil {
		t.Fatal("malformed line")
	}
	if _, err = s.approvePreview(ctx, a, []byte(`{"version":1}`)); err == nil {
		t.Fatal("empty targeting")
	}
	other := controlStore(t)
	if other.withdrawPreview(ctx, &approvedPreview{key: tg.Edition{Tenant: a.Tenant}}) == nil {
		t.Fatal("foreign withdrawal")
	}
	for _, edit := range []func(*previewStamp){
		func(x *previewStamp) { x.Line[0]++ },
		func(x *previewStamp) { x.Tenant[0]++ },
		func(x *previewStamp) { x.Revision++ },
		func(x *previewStamp) { x.Version++ },
		func(x *previewStamp) { x.Generation++ },
		func(x *previewStamp) { x.Clock++ },
	} {
		bad := a
		edit(&bad)
		if _, err = s.approvePreview(ctx, bad, raw); err == nil {
			t.Fatal("wrong scope")
		}
	}
}

func assertPreviewOutput(t *testing.T, resp *http.Response, opportunity tg.ID, code int, n int32) {
	t.Helper()
	payload, readErr := io.ReadAll(io.LimitReader(resp.Body, 512))
	if err := resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if readErr != nil || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("cache or read", readErr)
	}

	if code == 403 && (len(payload) != 0 || n != 0) {
		t.Fatal("denied preview disclosed data")
	}
	if code == 200 && (n != 1 || strings.TrimSpace(string(payload)) != `{"id":"`+hex.EncodeToString(opportunity[:])+`","nbr":2}`) {
		t.Fatal("expected only no-bid")
	}
}
