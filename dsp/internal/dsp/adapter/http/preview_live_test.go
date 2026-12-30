//go:build targetinglive

package http_test

import (
	"bytes"
	"crypto/sha256"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	adapter "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	tg "github.com/songfei1983/open-ads/dsp/internal/dsp/targeting"
)

const previewBody = `{"id":"01000000000000000000000000000000","imp":[{"id":"1","banner":{"w":300,"h":250}}],"device":{"devicetype":4,"os":"iOS","osv":"17.1","language":"en","carrier":"test-a","geo":{"country":"USA","region":"CA"}}}`

func previewFixture(t *testing.T, key tg.Edition) *decision.PreviewBook {
	t.Helper()
	const id = "02000000000000000000000000000000"
	m := &snapshot.Manifest{Version: key.Manifest, Campaigns: map[string]domain.Campaign{"c": {ID: "c", Active: true, LineItemIDs: []string{id}}}, LineItems: map[string]domain.LineItem{id: {ID: id, CampaignID: "c", Active: true, BidCPMMicros: 200, CreativeIDs: []string{"a"}}}, Creatives: map[string]domain.Creative{"a": {ID: "a", Active: true, AssetMeta: domain.AssetMeta{Host: "asset.test", MIMEType: "image/png", SizeKB: 1, AssetRef: "test", Hash: "test"}}}}
	rules := map[string]decision.ContextRule{id: {Scope: tg.Scope{Tenant: key.Tenant, Line: tg.ID{2}, Revision: 1}, Raw: []byte(`{"version":1,"include.country":["US"],"include.region":["US-CA"],"include.os":["ios"],"include.version":["ios/17.1"],"include.device":["mobile"],"include.language":["en"],"include.carrier":["test-a"]}`)}}
	book, err := decision.CompilePreview(key, m, rules, []domain.WhiteListEntry{{Host: "asset.test", MIME: "image/png"}})
	if err != nil {
		t.Fatal(err)
	}
	return book
}

func TestSignedTargetPreview(t *testing.T) {
	var logs bytes.Buffer
	server := adapter.NewServer(&config.Config{ServiceName: "dsp", BidTimeout: time.Second, InboundSignatureTTL: time.Minute, InboundSeats: []config.InboundSeat{{SeatID: "a", APIKey: seatSecretA}, {SeatID: "b", APIKey: seatSecretB}}}, slog.New(slog.NewTextHandler(&logs, nil)))
	key := tg.Edition{Tenant: tg.ID{7}, Manifest: "v1"}
	now := time.Now().UTC()
	grant := adapter.ContextGrant{Edition: key, Opportunity: tg.ID{1}, Digest: sha256.Sum256([]byte(previewBody)), Seat: "a", From: now.Add(-time.Minute), Until: now.Add(time.Minute), Fields: "carrier,country,device,language,os,region,version"}
	var active atomic.Pointer[adapter.ContextGrant]
	active.Store(&grant)
	var hits atomic.Int32
	ts := httptest.NewServer(server.TargetPreview(key, previewFixture(t, key), active.Load, func(candidate bool) {
		if candidate {
			hits.Add(1)
		}
	}))
	defer ts.Close()
	send := func(seat, secret, body string, status int) {
		t.Helper()
		req := signedSeatBidRequest(t, ts.URL, seat, secret, body, time.Now())
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer closeTestResource(t, resp.Body)
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status || strings.Contains(string(data), "seatbid") || strings.Contains(string(data), "test-a") {
			t.Fatalf("status %d expected %d", resp.StatusCode, status)
		}
	}
	send("a", seatSecretB, previewBody, 401)
	send("b", seatSecretB, previewBody, 403)
	send("a", seatSecretA, previewBody, 200)
	if hits.Load() != 1 {
		t.Fatal("no authorized candidate")
	}
	for _, edit := range []func(*adapter.ContextGrant){
		func(g *adapter.ContextGrant) { g.Tenant[0]++ }, func(g *adapter.ContextGrant) { g.Manifest = "stale" }, func(g *adapter.ContextGrant) { g.Opportunity[0]++ }, func(g *adapter.ContextGrant) { g.Until = now }, func(g *adapter.ContextGrant) { g.Fields = "country" }, func(g *adapter.ContextGrant) { g.Digest[0]++ },
	} {
		other := grant
		edit(&other)
		active.Store(&other)
		send("a", seatSecretA, previewBody, 403)
	}
	active.Store(nil)
	send("a", seatSecretA, previewBody, 403)
	for _, extra := range []string{`"user":{"id":"private-test"}`, `"ext":{"authorized":true}`, `"device":{"ip":"192.0.2.1","geo":{"lat":42}}`} {
		body := strings.TrimSuffix(previewBody, "}") + "," + extra + "}"
		other := grant
		other.Digest = sha256.Sum256([]byte(body))
		active.Store(&other)
		send("a", seatSecretA, body, 400)
	}
	if hits.Load() != 1 || strings.Contains(logs.String(), "private-test") || strings.Contains(logs.String(), "192.0.2.1") {
		t.Fatal("leak or unexpected candidate")
	}
}

func TestTargetWithdrawalAndReplay(t *testing.T) {
	server := adapter.NewServer(&config.Config{ServiceName: "dsp", BidTimeout: time.Second, InboundSignatureTTL: time.Minute, InboundSeats: []config.InboundSeat{{SeatID: "a", APIKey: seatSecretA}}}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	key := tg.Edition{Tenant: tg.ID{7}, Manifest: "v1"}
	now := time.Now().UTC()
	grant := adapter.ContextGrant{Edition: key, Opportunity: tg.ID{1}, Digest: sha256.Sum256([]byte(previewBody)), Seat: "a", From: now.Add(-time.Minute), Until: now.Add(time.Minute), Fields: "carrier,country,device,language,os,region,version"}
	var reads atomic.Int32
	current := func() *adapter.ContextGrant {
		if reads.Add(1) == 1 {
			return &grant
		}
		return nil
	}
	ts := httptest.NewServer(server.TargetPreview(key, previewFixture(t, key), current, func(bool) { t.Error("observed after withdrawal") }))
	defer ts.Close()
	first := signedSeatBidRequest(t, ts.URL, "a", seatSecretA, previewBody, time.Now())
	for _, status := range []int{403, 401} {
		req := signedSeatBidRequest(t, ts.URL, "a", seatSecretA, previewBody, time.Now())
		req.Header = first.Header.Clone()
		resp, err := ts.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != status {
			t.Fatal(resp.StatusCode)
		}
	}
	if reads.Load() != 2 {
		t.Fatal("replay reached grant lookup")
	}
}
