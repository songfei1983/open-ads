//go:build draftlive

package control

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/identity/rbac"
)

type pubProbe struct {
	*delegation
	srv                  *httptest.Server
	reviewerA, reviewerB string
}

func (d *delegation) reviewers(t *testing.T) {
	actor := rbac.ID{14}
	for _, id := range []rbac.ID{d.a, d.b} {
		draftSQL(t, d.iam, "INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", id[:], actor[:])
		draftSQL(t, d.iam, "INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", id[:], actor[:], actor[:], raw(ctlItem))
		draftSQL(t, d.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'reviewer','advertiser',?)", id[:], actor[:], actor[:], raw(ctlItem))
	}
}

func (d *delegation) publisher(t *testing.T, files *assets.FileStore) *pubProbe {
	cfg, sessions := d.scopes()
	p := &pubProbe{delegation: d, reviewerA: rand.Text() + rand.Text(), reviewerB: rand.Text() + rand.Text()}
	for key, base := range map[string]string{p.reviewerA: d.owner, p.reviewerB: d.agent} {
		s := sessions[base]
		s.Subject.Actor, s.Subject.Membership = rbac.ID{14}, rbac.ID{14}
		s.Subject.Organization, s.Subject.Kind = rbac.ID(raw(ctlItem)), "advertiser"
		s.Grants = []rbac.Binding{{Role: "reviewer", Scope: "advertiser", Target: s.Subject.Organization}}
		sessions[key] = s
	}
	h, err := NewSyntheticPublicationHandler(d.iam, d.supply, d.demand, cfg, sessions, files)
	if err != nil {
		t.Fatal(err)
	}
	p.srv = httptest.NewServer(h)
	t.Cleanup(p.srv.Close)
	return p
}

func (p *pubProbe) post(t *testing.T, key, path string, want int) string {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), "POST", p.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(uploadPNG(t, 8))
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("X-Actor", "forged")
	r.Header.Set("If-Match", `"1"`)
	r.Header.Set("X-Asset-SHA256", hex.EncodeToString(sum[:]))
	r.Header.Set("Idempotency-Key", ctlCampaign)
	res, err := p.srv.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(res.Body)
	if res.StatusCode != want {
		t.Fatalf("%s got %d want %d", path, res.StatusCode, want)
	}
	if want != 200 && want != 202 {
		return ""
	}
	var data map[string]string
	if err := json.NewDecoder(res.Body).Decode(&data); err != nil || len(data["event_id"]) != 32 || data["status"] != "recorded" {
		t.Fatal(err, data)
	}
	return data["event_id"]
}

func (d *delegation) counts(t *testing.T, want int) {
	t.Helper()
	a, b, reviewer := rbac.ID{4}, rbac.ID{8}, rbac.ID{14}
	var receipts, projections, events, clock, valid int
	err := d.demand.QueryRowContext(t.Context(), `SELECT (SELECT COUNT(*) FROM synthetic_publish_receipt),
 (SELECT COUNT(*) FROM dsp_published_config),(SELECT COUNT(*) FROM dsp_config_outbox),
 (SELECT COALESCE(SUM(manifest_version),0) FROM dsp_config_manifest_clock),COUNT(*)
 FROM synthetic_publish_receipt r JOIN dsp_config_outbox o ON o.event_id=r.event_id AND o.tenant_id=r.tenant_id AND o.aggregate_id=r.campaign_id AND o.aggregate_version=r.version
 JOIN synthetic_campaign_review v ON v.tenant_id=r.tenant_id AND v.campaign_id=r.campaign_id AND v.epoch=r.epoch AND v.asset_id=r.asset_id
 WHERE o.published_at IS NULL AND v.decision='approved' AND v.reviewer_id=? AND
 ((r.actor_id=? AND r.tenant_id=? AND r.epoch=1) OR (r.actor_id=? AND r.tenant_id=? AND r.epoch=2))`, reviewer[:], a[:], d.a[:], b[:], d.b[:]).Scan(&receipts, &projections, &events, &clock, &valid)
	if err != nil || receipts != want || projections != want || events != want || clock != want || valid != want {
		t.Fatal(err, receipts, projections, events, clock, valid)
	}
}

func TestPublicationLive(t *testing.T) {
	d := openDelegation(t)
	d.reviewers(t)
	files := privateFiles(t, os.Getenv("PRIVATE_ASSETS"))
	p := d.publisher(t, files)
	srv := d.assetServer(t, files, rand.Text()+rand.Text())
	makePath := func(key string) string {
		campaign := d.request(t, key, "POST", draftPath, draftBody, 201)
		asset := assetHTTP(t, srv, key, uploadPath, uploadPNG(t, 8), 201)
		return draftPath + "/" + campaign.ID + "/assets/" + asset + "/"
	}
	a, b := makePath(d.owner), makePath(d.agent)
	p.post(t, d.agent, b+"publish", 404)
	p.post(t, d.finance, b+"approved", 404)
	p.post(t, d.agent, b+"approved", 404)
	p.post(t, p.reviewerB, b+"rejected", 204)
	p.post(t, p.reviewerB, b+"approved", 409)
	p.post(t, d.agent, b+"publish", 404)
	p.post(t, p.reviewerA, a+"approved", 204)
	p.post(t, d.agent, a+"publish", 404)
	p.post(t, d.agent, strings.Replace(b, ctlItem, ctlCampaign, 1)+"publish", 404)
	p.post(t, d.owner, a+"receipt", 404)
	draftSQL(t, d.demand, "CREATE TRIGGER block_publication BEFORE INSERT ON synthetic_publish_receipt FOR EACH ROW SIGNAL SQLSTATE '45000'")
	p.post(t, d.owner, a+"publish", 503)
	d.counts(t, 0)
	draftSQL(t, d.demand, "DROP TRIGGER block_publication")
	event := p.post(t, d.owner, a+"publish", 202)
	if event != p.post(t, d.owner, a+"receipt", 200) {
		t.Fatal("wrong event")
	}
	d.counts(t, 1)
	// Use a distinct request and campaign for an approved agency submission.
	next := strings.Replace(draftBody, "2026", "2027", 1)
	item := d.createSecond(t, next)
	second := draftPath + "/" + item + "/assets/" + strings.Split(b, "/assets/")[1]
	p.post(t, p.reviewerB, second+"approved", 204)
	p.post(t, d.agent, second+"publish", 202)
	d.counts(t, 2)
}

func (d *delegation) createSecond(t *testing.T, body string) string {
	req, err := http.NewRequestWithContext(t.Context(), "POST", d.server.URL+draftPath, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+d.agent)
	req.Header.Set("Idempotency-Key", ctlItem)
	res, err := d.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(res.Body)
	var item Campaign
	if err := json.NewDecoder(res.Body).Decode(&item); err != nil || res.StatusCode != 201 {
		t.Fatal(err, res.StatusCode)
	}
	return item.ID
}

func TestPublicationRestart(t *testing.T) {
	d := &delegation{openDraftProbe(t), rand.Text() + rand.Text(), rand.Text() + rand.Text(), rand.Text() + rand.Text()}
	p := d.publisher(t, privateFiles(t, os.Getenv("PRIVATE_ASSETS")))
	var campaign, asset, event []byte
	err := d.demand.QueryRowContext(t.Context(), "SELECT campaign_id,asset_id,event_id FROM synthetic_publish_receipt WHERE tenant_id=?", d.b[:]).Scan(&campaign, &asset, &event)
	if err != nil {
		t.Fatal(err)
	}
	path := draftPath + "/" + hex.EncodeToString(campaign) + "/assets/" + hex.EncodeToString(asset) + "/"
	for _, op := range []string{"receipt", "publish"} {
		status := 200
		if op == "publish" {
			status = 202
		}
		if p.post(t, d.agent, path+op, status) != hex.EncodeToString(event) {
			t.Fatal("wrong replay")
		}
	}
	d.vote(t, true)
	p.post(t, d.agent, path+"publish", 503)
	p.post(t, d.agent, path+"receipt", 503)
	d.counts(t, 2)
}
