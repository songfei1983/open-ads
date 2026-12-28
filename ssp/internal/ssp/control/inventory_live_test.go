//go:build inventorylive

package control

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/identity/rbac"
)

type inventoryProbe struct {
	iam, supply, demand *sql.DB
	server              *httptest.Server
	a, b                rbac.ID
}

func inventoryDB(t *testing.T, env, name string) *sql.DB {
	t.Helper()
	cfg := mysql.NewConfig()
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

func inventorySQL(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

const slotPath = "/admin/v2/publishers/"

func probeInventory(t *testing.T) *inventoryProbe {
	return probeWithCredentials(t, parentID, policyID)
}
func probeWithCredentials(t *testing.T, first, second string) *inventoryProbe {
	p := &inventoryProbe{iam: inventoryDB(t, "RBAC_LIVE_ADDR", "iam"), supply: inventoryDB(t, "RBAC_SUPPLY_ADDR", "ssp_db"), demand: inventoryDB(t, "RBAC_DEMAND_ADDR", "dsp_db"), a: rbac.ID{15: 1}, b: rbac.ID{15: 2}}
	sessions := map[string]rbac.Session{}
	for key, id := range map[string]rbac.ID{first: p.a, second: p.b} {
		subject := rbac.Principal{Tenant: id, Actor: rbac.ID{4}, Membership: rbac.ID{5}, Organization: rbac.ID(parentKey), Kind: "publisher", Epoch: 1}
		sessions[key] = rbac.Session{Subject: subject, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "publisher_operator", Scope: "publisher", Target: subject.Organization}}}
	}
	h, err := NewSyntheticInventoryHandler(p.iam, p.supply, p.demand, []rbac.ID{p.a, p.b}, sessions)
	if err != nil {
		t.Fatal(err)
	}
	p.server = httptest.NewServer(h)
	t.Cleanup(p.server.Close)
	return p
}

func (p *inventoryProbe) seed(t *testing.T, id rbac.ID, name string) {
	ctx := t.Context()
	a, m := rbac.ID{4}, rbac.ID{5}
	inventorySQL(t, p.iam, "INSERT INTO tenant VALUES (?,1)", id[:])
	inventorySQL(t, p.iam, "INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'same','publisher')", id[:], parentKey)
	inventorySQL(t, p.iam, "INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", id[:], a[:])
	inventorySQL(t, p.iam, "INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", id[:], m[:], a[:], parentKey)
	inventorySQL(t, p.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'publisher_operator','publisher',?)", id[:], m[:], m[:], parentKey)
	inventorySQL(t, p.supply, "INSERT INTO tenant_fence VALUES (?,'supply',1)", id[:])
	inventorySQL(t, p.demand, "INSERT INTO tenant_fence VALUES (?,'demand',1)", id[:])
	f, err := rbac.NewFence(p.iam, p.supply, p.demand)
	if err != nil || f.Recover(ctx, id) != nil {
		t.Fatal("bootstrap")
	}
	store, err := NewSQLStore(p.supply, hex.EncodeToString(id[:]))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureTenant(ctx, name); err != nil {
		t.Fatal(err)
	}
	inventorySQL(t, p.supply, "INSERT INTO publisher(tenant_id,publisher_id,name,status,version,created_at,updated_at) VALUES (?,?,'media','draft',1,NOW(),NOW())", id[:], parentKey)
	site, err := store.CreateProperty(ctx, PropertyInput{PublisherID: parentID, Name: "site", Type: "site", ExternalID: "example.test"})
	if err != nil {
		t.Fatal(err)
	}
	policy, err := store.CreateAuctionPolicy(ctx, AuctionPolicyInput{Name: "first price"})
	if err != nil {
		t.Fatal(err)
	}
	slot, err := store.CreatePlacement(ctx, PlacementInput{PropertyID: site.ID, AuctionPolicyID: policy.ID, Name: name, MediaType: "banner", Width: 728, Height: 90, FloorCPMMicros: 1200000, Currency: "USD", PrivacyPolicy: "consent_required", AllowedOrigins: []string{"https://example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	inventorySQL(t, p.supply, "UPDATE placement SET placement_id=? WHERE tenant_id=? AND placement_id=UNHEX(?)", resourceKey, id[:], slot.ID)
	for _, obj := range [][2]string{{AggregatePublisher, parentID}, {AggregateProperty, site.ID}, {AggregateAuctionPolicy, policy.ID}} {
		if _, err := store.Publish(ctx, obj[0], obj[1], 1); err != nil {
			t.Fatal(err)
		}
	}
}

func (p *inventoryProbe) request(t *testing.T, key, method, path string, want int) inventoryItem {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, p.server.URL+path, strings.NewReader(`{"version":1}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("X-Actor", "fake")
	req.Header.Set("X-Tenant-ID", policyID)
	resp, err := p.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var row inventoryItem
	err = json.NewDecoder(resp.Body).Decode(&row)
	if closeErr := resp.Body.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if resp.StatusCode != want || want < 300 && err != nil {
		t.Fatal(method, resp.StatusCode, want, err)
	}
	return row
}

func (p *inventoryProbe) assertPublished(t *testing.T, tenant rbac.ID, want int) {
	t.Helper()
	var version, outbox, receipts, projection int
	actor := rbac.ID{4}
	err := p.supply.QueryRowContext(t.Context(), `SELECT version,
 (SELECT count(*) FROM ssp_config_outbox WHERE tenant_id=? AND aggregate_type='placement' AND published_at IS NULL),
 (SELECT count(*) FROM synthetic_placement_publish WHERE tenant_id=? AND actor_id=? AND epoch=1),
 (SELECT count(*) FROM ssp_published_config WHERE tenant_id=? AND aggregate_type='placement')
 FROM placement WHERE tenant_id=? AND placement_id=?`, tenant[:], tenant[:], actor[:], tenant[:], tenant[:], resourceKey).Scan(&version, &outbox, &receipts, &projection)
	if err != nil || version != 1+want || outbox != want || receipts != want || projection != want {
		t.Fatal(err, version, outbox, receipts, projection)
	}
}

func TestInventoryLive(t *testing.T) {
	p := probeInventory(t)
	p.seed(t, p.a, "A")
	p.seed(t, p.b, "B")
	path := slotPath + parentID + "/placements/" + resourceID
	if p.request(t, parentID, "GET", path, 200).Name != "A" || p.request(t, policyID, "GET", path, 200).Name != "B" {
		t.Fatal("tenant leak")
	}
	// Temporarily give only B this placement ID. An A credential cannot publish it.
	inventorySQL(t, p.supply, "UPDATE placement SET placement_id=? WHERE tenant_id=? AND placement_id=?", policyKey, p.b[:], resourceKey)
	p.request(t, parentID, "POST", strings.Replace(path, resourceID, policyID, 1)+"/publish", 404)
	inventorySQL(t, p.supply, "UPDATE placement SET placement_id=? WHERE tenant_id=? AND placement_id=?", resourceKey, p.b[:], policyKey)
	p.request(t, parentID, "POST", strings.Replace(path, parentID, policyID, 1)+"/publish", 404)
	p.request(t, parentID, "POST", "/admin/v1/placements", 404)
	inventorySQL(t, p.supply, "CREATE TRIGGER deny_receipt BEFORE INSERT ON synthetic_placement_publish FOR EACH ROW SIGNAL SQLSTATE '45000'")
	p.request(t, parentID, "POST", path+"/publish", 503)
	inventorySQL(t, p.supply, "DROP TRIGGER deny_receipt")
	p.assertPublished(t, p.a, 0)
	p.request(t, parentID, "POST", path+"/publish", 202)
	p.request(t, parentID, "POST", path+"/publish", 202)
	p.assertPublished(t, p.a, 1)
	p.assertPublished(t, p.b, 0)
	inventorySQL(t, p.iam, "UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id=?", p.b[:])
	p.request(t, policyID, "POST", path+"/publish", 404)
}

func TestInventoryRestart(t *testing.T) {
	p := probeInventory(t)
	path := slotPath + parentID + "/placements/" + resourceID
	p.request(t, policyID, "GET", path, 404)
	p.request(t, parentID, "POST", path+"/publish", 202)
	p.assertPublished(t, p.a, 1)
	p.assertPublished(t, p.b, 0)
	inventorySQL(t, p.iam, "UPDATE tenant SET epoch=2 WHERE tenant_id=?", p.a[:])
	p.request(t, parentID, "POST", path+"/publish", 503)
}
