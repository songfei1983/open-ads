//go:build draftlive

package control

import (
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/identity/rbac"
)

type draftProbe struct {
	iam, supply, demand *sql.DB
	server              *httptest.Server
	a, b                rbac.ID
}

func draftDB(t *testing.T, env, name string) *sql.DB {
	t.Helper()
	return draftClockDB(t, env, name, time.Time{})
}
func draftClockDB(t *testing.T, env, name string, at time.Time) *sql.DB {
	cfg := mysql.NewConfig()
	if !at.IsZero() {
		cfg.Params = map[string]string{"timestamp": strconv.FormatInt(at.Unix(), 10)}
	}
	cfg.Net, cfg.Addr, cfg.DBName = "tcp", os.Getenv(env), name
	cfg.ParseTime = true
	cfg.User, cfg.Passwd = "probe", os.Getenv("RBAC_LIVE_PASSWORD")
	if !strings.HasPrefix(cfg.Addr, "127.0.0.1:") || cfg.Passwd == "" {
		t.Fatal("dedicated databases required")
	}
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func openDraftProbe(t *testing.T) *draftProbe {
	t.Helper()
	p := &draftProbe{iam: draftDB(t, "RBAC_LIVE_ADDR", "iam"), supply: draftDB(t, "RBAC_SUPPLY_ADDR", "ssp_db"), demand: draftDB(t, "RBAC_DEMAND_ADDR", "dsp_db"), a: rbac.ID{15: 1}, b: rbac.ID{15: 2}}
	adv := rbac.ID(raw(ctlItem))
	cfg := make([]DraftTenant, 0, 2)
	credentials := map[string]rbac.Session{}
	for token, tenant := range map[string]rbac.ID{ctlTenant: p.a, ctlCreative: p.b} {
		cfg = append(cfg, DraftTenant{tenant, []rbac.ID{adv}})
		subject := rbac.Principal{Tenant: tenant, Actor: rbac.ID{4}, Membership: rbac.ID{5}, Organization: adv, Kind: "advertiser", Epoch: 1}
		credentials[token] = rbac.Session{Subject: subject, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "advertiser_operator", Scope: "advertiser", Target: adv}}}
	}
	h, err := NewSyntheticCampaignHandler(p.iam, p.supply, p.demand, cfg, credentials)
	if err != nil {
		t.Fatal(err)
	}
	p.server = httptest.NewServer(h)
	t.Cleanup(p.server.Close)
	return p
}

func draftSQL(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func (p *draftProbe) seed(t *testing.T) {
	a, m, adv := rbac.ID{4}, rbac.ID{5}, raw(ctlItem)
	draftSQL(t, p.demand, "INSERT INTO tenant VALUES (?,'B','active','USD',UTC_TIMESTAMP(6),UTC_TIMESTAMP(6),1)", p.b[:])
	fence, err := rbac.NewFence(p.iam, p.supply, p.demand)
	if err != nil {
		t.Fatal(err)
	}
	for _, tenant := range []rbac.ID{p.a, p.b} {
		id := tenant[:]
		draftSQL(t, p.iam, "INSERT INTO tenant VALUES (?,1)", id)
		draftSQL(t, p.iam, "INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'same','advertiser')", id, adv)
		draftSQL(t, p.iam, "INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", id, a[:])
		draftSQL(t, p.iam, "INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", id, m[:], a[:], adv)
		draftSQL(t, p.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'advertiser_operator','advertiser',?)", id, m[:], m[:], adv)
		draftSQL(t, p.supply, "INSERT INTO tenant_fence VALUES (?,'supply',1)", id)
		draftSQL(t, p.demand, "INSERT INTO tenant_fence VALUES (?,'demand',1)", id)
		draftSQL(t, p.demand, "INSERT INTO advertiser(tenant_id,advertiser_id,status,default_currency,version,updated_at) VALUES (?,?,'active','USD',1,UTC_TIMESTAMP(6))", id, adv)
		if err := fence.Recover(t.Context(), tenant); err != nil {
			t.Fatal(err)
		}
	}
}

func (p *draftProbe) request(t *testing.T, token, method, path, body string, status int) Campaign {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, p.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Idempotency-Key", ctlCampaign)
	req.Header.Set("X-Actor", "forged")
	req.Header.Set("X-Tenant-ID", ctlCreative)
	resp, err := p.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(resp.Body)
	if closeErr := resp.Body.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || resp.StatusCode != status || strings.Contains(string(data), token) {
		t.Fatalf("%s status %d want %d", method, resp.StatusCode, status)
	}
	var item Campaign
	if status < 300 {
		if err := json.Unmarshal(data, &item); err != nil || item.Status != "paused" || item.PublishStatus != "draft" {
			t.Fatal("draft contract", err)
		}
	}
	return item
}

func TestDraftLive(t *testing.T) {
	p := openDraftProbe(t)
	p.seed(t)
	draftSQL(t, p.demand, "CREATE TRIGGER block_receipt BEFORE INSERT ON synthetic_campaign_receipt FOR EACH ROW SIGNAL SQLSTATE '45000'")
	p.request(t, ctlTenant, "POST", draftPath, draftBody, 503)
	draftSQL(t, p.demand, "DROP TRIGGER block_receipt")
	p.checkState(t, 0)
	a := p.request(t, ctlTenant, "POST", draftPath, draftBody, 201)
	b := p.request(t, ctlCreative, "POST", draftPath, strings.Replace(draftBody, "2026", "2027", 1), 201)
	if a.ID == b.ID {
		t.Fatal("shared replay key")
	}
	p.request(t, ctlTenant, "GET", draftPath+"/"+b.ID, "", 404)
	p.request(t, ctlCreative, "GET", draftPath+"/"+a.ID, "", 404)
	p.request(t, ctlTenant, "POST", draftPath, strings.Replace(draftBody, "2026", "2028", 1), 409)
	p.request(t, ctlTenant, "POST", strings.Replace(draftPath, ctlItem, ctlCampaign, 1), draftBody, 404)
	p.request(t, ctlTenant, "POST", draftPath+"/"+a.ID+"/publish", "", 404)
	p.request(t, ctlTenant, "POST", "/admin/v1/campaigns", draftBody, 404)
	p.checkState(t, 2)
	p.sameCampaignID(t)
	draftSQL(t, p.iam, "UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id=?", p.a[:])
	p.request(t, ctlTenant, "POST", draftPath, draftBody, 404)
	p.request(t, ctlTenant, "GET", draftPath+"/"+a.ID, "", 404)
	p.request(t, ctlCreative, "GET", draftPath+"/"+b.ID, "", 200)
}

func (p *draftProbe) checkState(t *testing.T, want int) {
	t.Helper()
	var campaigns, receipts, published, legacy int
	actor := rbac.ID{4}
	err := p.demand.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM campaign),
 (SELECT count(*) FROM synthetic_campaign_receipt WHERE actor_id=? AND epoch=1),
 (SELECT count(*) FROM dsp_config_outbox),(SELECT count(*) FROM tenant WHERE tenant_id=? AND display_name='Sandbox' AND version=1)`, actor[:], p.a[:]).Scan(&campaigns, &receipts, &published, &legacy)
	if err != nil || campaigns != want || receipts != want || published != 0 || legacy != 1 {
		t.Fatal("state", err, campaigns, receipts, published, legacy)
	}
}

func TestDraftRestart(t *testing.T) {
	p := openDraftProbe(t)
	p.request(t, ctlTenant, "POST", draftPath, draftBody, 404)
	b := p.request(t, ctlCreative, "POST", draftPath, strings.Replace(draftBody, "2026", "2027", 1), 201)
	if b.StartsAt.Year() != 2027 {
		t.Fatal("wrong tenant")
	}
	p.checkState(t, 4)
	draftSQL(t, p.iam, "UPDATE tenant SET epoch=2 WHERE tenant_id=?", p.b[:])
	p.request(t, ctlCreative, "POST", draftPath, draftBody, 503)
	p.request(t, ctlCreative, "GET", draftPath+"/"+b.ID, "", 503)
	p.checkState(t, 4)
}

// Seed an intentional primary-key collision across tenants, without changing
// the server-generated ID contract for new HTTP drafts.
func (p *draftProbe) sameCampaignID(t *testing.T) {
	actor := rbac.ID{4}
	for i, tenant := range []rbac.ID{p.a, p.b} {
		draftSQL(t, p.demand, `INSERT INTO campaign(tenant_id,campaign_id,advertiser_id,status,starts_at,version,updated_at)
 VALUES (?,?,?,'paused',?,1,UTC_TIMESTAMP(6))`, tenant[:], raw(ctlCampaign), raw(ctlItem), time.Date(2030+i, 1, 1, 0, 0, 0, 0, time.UTC))
		draftSQL(t, p.demand, `INSERT INTO synthetic_campaign_receipt VALUES (?,?,?,?,?,1,UTC_TIMESTAMP(6))`, tenant[:], raw(ctlItem), actor[:], raw(ctlItem), raw(ctlCampaign))
	}
	for i, key := range []string{ctlTenant, ctlCreative} {
		row := p.request(t, key, "GET", draftPath+"/"+ctlCampaign, "", 200)
		if row.ID != ctlCampaign || row.StartsAt.Year() != 2030+i {
			t.Fatal("same-ID tenant leak")
		}
	}
}
