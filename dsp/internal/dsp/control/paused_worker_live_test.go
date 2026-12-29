//go:build draftlive && inventorylive

package control

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
	"github.com/songfei1983/open-ads/identity/rbac"
)

type workerProbe struct {
	*delegation
	worker *PausedWorker
	adv    rbac.ID
}

func workerFixture(t *testing.T, d *delegation) *workerProbe {
	cfg, sessions := d.scopes()
	client := &valkey.Client{Address: os.Getenv("PAUSED_ADDR"), Password: os.Getenv("RBAC_LIVE_PASSWORD"), Timeout: time.Second}
	if !strings.HasPrefix(client.Address, "127.0.0.1:") || client.Password == "" {
		t.Fatal("private cache required")
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	files := privateFiles(t, os.Getenv("PRIVATE_ASSETS"))
	w, err := NewSyntheticPausedWorker(d.iam, d.supply, d.demand, cfg, sessions, files, client)
	if err != nil {
		t.Fatal(err)
	}
	return &workerProbe{d, w, rbac.ID(raw(ctlItem))}
}

func (p *workerProbe) seedJobs(t *testing.T) {
	p.reviewers(t)
	pub := p.publisher(t, p.worker.files)
	srv := p.assetServer(t, p.worker.files, rand.Text()+rand.Text())
	t.Run("simultaneous", func(t *testing.T) {
		for i, id := range []rbac.ID{p.a, p.b} {
			t.Run([]string{"A", "B"}[i], func(t *testing.T) {
				t.Parallel()
				actor := []rbac.ID{{4}, {8}}[i]
				key := []string{p.owner, p.agent}[i]
				reviewer := []string{pub.reviewerA, pub.reviewerB}[i]
				// Force a collision only in the fixture. HTTP drafts normally allocate IDs.
				draftSQL(t, p.demand, `INSERT INTO campaign(tenant_id,campaign_id,advertiser_id,status,starts_at,version,updated_at)
 VALUES (?,?,?,'paused',?,1,UTC_TIMESTAMP(6))`, id[:], raw(ctlCampaign), raw(ctlItem), time.Date(2030+i, 1, 1, 0, 0, 0, 0, time.UTC))
				draftSQL(t, p.demand, "INSERT INTO synthetic_campaign_receipt VALUES (?,?,?,?,?,?,UTC_TIMESTAMP(6))", id[:], raw(ctlItem), actor[:], raw(ctlItem), raw(ctlCampaign), i+1)
				if i == 1 {
					assetHTTP(t, srv, key, strings.Replace(uploadPath, ctlItem, ctlCampaign, 1), uploadPNG(t, 8), 404)
				}
				asset := assetHTTP(t, srv, key, uploadPath, uploadPNG(t, 8), 201)
				path := draftPath + "/" + ctlCampaign + "/assets/" + asset + "/"
				pub.post(t, reviewer, path+"approved", 204)
				if i == 1 {
					pub.post(t, key, strings.Replace(path, ctlItem, ctlCampaign, 1)+"publish", 404)
				}
				pub.post(t, key, path+"publish", 202)
			})
		}
	})
	p.counts(t, 2)
}

func (p *workerProbe) event(t *testing.T, id rbac.ID) (string, string) {
	t.Helper()
	var rawID []byte
	var epoch uint64
	if err := p.demand.QueryRowContext(t.Context(), "SELECT event_id,epoch FROM synthetic_publish_receipt WHERE tenant_id=?", id[:]).Scan(&rawID, &epoch); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(rawID), fmt.Sprintf("synthetic:paused:{%x:%s}:%d:%s:1:%x", id, ctlItem, epoch, ctlCampaign, rawID)
}

func (p *workerProbe) cache(t *testing.T, args ...string) any {
	t.Helper()
	v, err := p.worker.cache.Do(t.Context(), args...)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func (p *workerProbe) check(t *testing.T, token, event string, year int) {
	t.Helper()
	row, err := p.worker.Read(t.Context(), token, p.adv, event)
	if year == 0 {
		if err == nil || row.ID != "" {
			t.Fatal("unexpected access")
		}
		return
	}
	if err != nil || row.Active || row.ID != ctlCampaign || row.StartsAt.Year() != year {
		t.Fatal("wrong projection", err, row)
	}
}

func TestPausedWorkerLive(t *testing.T) {
	p := workerFixture(t, openDelegation(t))
	p.seedJobs(t)
	a, ka := p.event(t, p.a)
	b, kb := p.event(t, p.b)
	w, ctx := p.worker, t.Context()
	if err := w.Reconcile(ctx, p.agent, p.adv, a); err == nil {
		t.Fatal("cross tenant")
	}
	if err := w.Reconcile(ctx, p.agent, rbac.ID(raw(ctlCampaign)), b); err == nil {
		t.Fatal("unassigned")
	}
	if err := w.Reconcile(ctx, p.finance, p.adv, b); err == nil {
		t.Fatal("finance")
	}
	draftSQL(t, p.demand, "CREATE TRIGGER fail_ack BEFORE UPDATE ON dsp_config_outbox FOR EACH ROW SIGNAL SQLSTATE '45000'")
	if _, err := w.Next(ctx, p.owner, p.adv); err == nil {
		t.Fatal("ack failure")
	}
	draftSQL(t, p.demand, "DROP TRIGGER fail_ack")
	p.counts(t, 2)
	p.check(t, p.owner, a, 0)
	if p.cache(t, "GET", ka) == nil || p.cache(t, "GET", kb) != nil {
		t.Fatal("cache boundary")
	}
	if got, err := w.Next(ctx, p.owner, p.adv); err != nil || got != a {
		t.Fatal(got, err)
	}
	p.check(t, p.owner, a, 2030)
	if got, err := w.Next(ctx, p.owner, p.adv); err != nil || got != "" {
		t.Fatal("repeat", err)
	}
	p.cache(t, "SET", kb, p.cache(t, "GET", ka).(string))
	if _, err := w.Next(ctx, p.agent, p.adv); err == nil {
		t.Fatal("wrong value")
	}
	p.check(t, p.agent, b, 0)
	p.cache(t, "DEL", kb)
	if p.cache(t, "GET", fmt.Sprintf("dsp:manifest:{%x}", p.a)) != nil {
		t.Fatal("delivery manifest")
	}
}

func TestPausedWorkerRestart(t *testing.T) {
	key := func() string { return rand.Text() + rand.Text() }
	p := workerFixture(t, &delegation{openDraftProbe(t), key(), key(), key()})
	a, ka := p.event(t, p.a)
	b, kb := p.event(t, p.b)
	ctx, w := t.Context(), p.worker
	if p.cache(t, "GET", ka) != nil {
		t.Fatal("expected cold cache")
	}
	if err := w.Reconcile(ctx, p.owner, p.adv, a); err != nil {
		t.Fatal(err)
	}
	draftSQL(t, p.demand, "UPDATE synthetic_upload_receipt SET asset_ref=REPLACE(asset_ref,?,?) WHERE tenant_id=?", hex.EncodeToString(p.b[:]), hex.EncodeToString(p.a[:]), p.b[:])
	if _, err := w.Next(ctx, p.agent, p.adv); err == nil || p.cache(t, "GET", kb) != nil {
		t.Fatal("foreign file")
	}
	draftSQL(t, p.demand, "UPDATE synthetic_upload_receipt SET asset_ref=REPLACE(asset_ref,?,?) WHERE tenant_id=?", hex.EncodeToString(p.a[:]), hex.EncodeToString(p.b[:]), p.b[:])
	if got, err := w.Next(ctx, p.agent, p.adv); err != nil || got != b {
		t.Fatal(got, err)
	}
	p.check(t, p.agent, b, 2031)
	p.rejectUnassignedRead(t, b)
	p.check(t, p.owner, b, 0)
	p.check(t, p.owner, a, 2030)
	if p.cache(t, "GET", ka) == p.cache(t, "GET", kb) || p.cache(t, "TTL", kb).(int64) <= 0 {
		t.Fatal("wrong keys")
	}
	delivery := p.approveRoutes(t)
	pending := p.queueAnother(t)
	p.vote(t, true)
	delivery(t)
	if err := w.Reconcile(ctx, p.agent, p.adv, pending); err == nil {
		t.Fatal("revoked pending event")
	}

	p.check(t, p.agent, b, 0)
	if err := w.Reconcile(ctx, p.agent, p.adv, b); err == nil {
		t.Fatal("stale retry")
	}
	if _, err := w.Next(ctx, p.agent, p.adv); err == nil {
		t.Fatal("revoked worker")
	}
	var n int
	if err := p.demand.QueryRowContext(ctx, "SELECT COUNT(*) FROM dsp_config_outbox WHERE tenant_id=? AND event_id=UNHEX(?) AND published_at IS NULL", p.b[:], pending).Scan(&n); err != nil || n != 1 {
		t.Fatal("lost pending event", err, n)
	}
	if p.cache(t, "DBSIZE") != int64(2) {
		t.Fatal("unexpected cache entry")
	}
	p.check(t, p.owner, a, 2030)
}

func (p *workerProbe) queueAnother(t *testing.T) string {
	cfg, sessions := p.scopes()
	h, err := NewSyntheticCampaignHandler(p.iam, p.supply, p.demand, cfg, sessions)
	if err != nil {
		t.Fatal(err)
	}
	p.server = httptest.NewServer(h)
	t.Cleanup(p.server.Close)
	campaign := p.request(t, p.agent, "POST", draftPath, draftBody, 201)
	var asset []byte
	if err := p.demand.QueryRowContext(t.Context(), "SELECT asset_id FROM synthetic_upload_receipt WHERE tenant_id=?", p.b[:]).Scan(&asset); err != nil {
		t.Fatal(err)
	}
	path := draftPath + "/" + campaign.ID + "/assets/" + hex.EncodeToString(asset) + "/"
	pub := p.publisher(t, p.worker.files)
	pub.post(t, pub.reviewerB, path+"approved", 204)
	req, err := http.NewRequestWithContext(t.Context(), "POST", pub.srv.URL+path+"publish", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+p.agent)
	req.Header.Set("If-Match", `"1"`)
	req.Header.Set("Idempotency-Key", ctlCreative)
	res, err := pub.srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(res.Body)
	var row map[string]string
	if err := json.NewDecoder(res.Body).Decode(&row); err != nil || res.StatusCode != 202 || len(row["event_id"]) != 32 {
		t.Fatal(err, res.StatusCode)
	}
	return row["event_id"]
}

func (p *workerProbe) rejectUnassignedRead(t *testing.T, event string) {
	t.Helper()
	if _, err := p.worker.Read(t.Context(), p.agent, rbac.ID(raw(ctlCampaign)), event); err == nil {
		t.Fatal("unassigned cache read")
	}
}
