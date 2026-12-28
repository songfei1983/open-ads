//go:build segmentlive

package control

import (
	"database/sql"
	"fmt"
	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/google/uuid"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/identity/rbac"
)

type segmentProbe struct {
	iam, supply, demand *sql.DB
	conn                clickhouse.Conn
	server              *httptest.Server
	a, b                rbac.ID
}

func segmentDB(t *testing.T, env, name string) *sql.DB {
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

func segmentSQL(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func probeSegment(t *testing.T) *segmentProbe {
	p := &segmentProbe{iam: segmentDB(t, "RBAC_LIVE_ADDR", "iam"), supply: segmentDB(t, "RBAC_SUPPLY_ADDR", "ssp_db"), demand: segmentDB(t, "RBAC_DEMAND_ADDR", "dsp_db"), a: rbac.ID{15: 1}, b: rbac.ID{15: 2}}
	sessions := map[string]rbac.Session{}
	for key, id := range map[string]rbac.ID{keyA: p.a, keyB: p.b} {
		subject := rbac.Principal{Tenant: id, Actor: rbac.ID{4}, Membership: rbac.ID{5}, Organization: home, Kind: "publisher", Epoch: 1}
		sessions[key] = rbac.Session{Subject: subject, Expires: time.Now().Add(time.Minute), Grants: []rbac.Binding{{Role: "tenant_admin", Scope: "tenant", Target: id}}}
	}
	conn, err := OpenClickHouse(t.Context(), os.Getenv("SEGMENT_ADDR"), "probe", os.Getenv("RBAC_LIVE_PASSWORD"), "dmp")
	if err != nil {
		t.Fatal(err)
	}
	p.conn = conn
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	h, err := NewSyntheticSegmentHandler(p.iam, conn, []rbac.ID{p.a, p.b}, sessions)
	if err != nil {
		t.Fatal(err)
	}
	p.server = httptest.NewServer(h)
	t.Cleanup(p.server.Close)
	return p
}

func (p *segmentProbe) seed(t *testing.T, id rbac.ID) {
	ctx := t.Context()
	a, m := rbac.ID{4}, rbac.ID{5}
	segmentSQL(t, p.iam, "INSERT INTO tenant VALUES (?,1)", id[:])
	segmentSQL(t, p.iam, "INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'same','publisher')", id[:], home[:])
	segmentSQL(t, p.iam, "INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", id[:], a[:])
	segmentSQL(t, p.iam, "INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", id[:], m[:], a[:], home[:])
	segmentSQL(t, p.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'tenant_admin','tenant',?)", id[:], m[:], m[:], id[:])
	segmentSQL(t, p.supply, "INSERT INTO tenant_fence VALUES (?,'supply',1)", id[:])
	segmentSQL(t, p.demand, "INSERT INTO tenant_fence VALUES (?,'demand',1)", id[:])
	f, err := rbac.NewFence(p.iam, p.supply, p.demand)
	if err != nil || f.Recover(ctx, id) != nil {
		t.Fatal("bootstrap")
	}
}

var home = rbac.ID{3}

const keyA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const keyB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func (p *segmentProbe) put(t *testing.T, id rbac.ID, key string, v uint64) {
	t.Helper()
	if err := p.conn.Exec(t.Context(), `INSERT INTO dmp_segment_definition_version (tenant_id,provider_id,segment_id,version,name,status) VALUES (?,'fake',?,?,'private','active')`, uuid.UUID(id), key, v); err != nil {
		t.Fatal(err)
	}
}

func (p *segmentProbe) get(t *testing.T, key, id string, status int, v int) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), "GET", p.server.URL+"/admin/v2/segments/"+id+"/version", nil)
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+key)
	r.Header.Set("X-Tenant-ID", uuid.UUID(p.b).String())
	res, err := p.server.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := res.Body.Close(); err != nil {
			t.Error(err)
		}
	}()
	b, err := io.ReadAll(res.Body)
	want := ""
	if status == 200 {
		want = fmt.Sprintf("{\"version\":%d}\n", v)
	}
	if err != nil || res.StatusCode != status || string(b) != want || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d %q, want %d %q", res.StatusCode, b, status, want)
	}
}

func TestSegmentLive(t *testing.T) {
	p := probeSegment(t)
	p.seed(t, p.a)
	p.seed(t, p.b)
	p.put(t, p.a, "same", 1)
	p.put(t, p.b, "same", 7)
	p.put(t, p.b, "only-b", 4)
	p.get(t, keyA, "same", 200, 1)
	p.get(t, keyB, "same", 200, 7)
	p.get(t, keyA, "only-b", 404, 0)
	p.get(t, keyB, "only-b", 200, 4)
	p.put(t, p.a, "same", 2)
	p.get(t, keyA, "same", 200, 2)
	segmentSQL(t, p.iam, "UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id=?", p.a[:])
	p.get(t, keyA, "same", 404, 0)
	segmentSQL(t, p.iam, "UPDATE tenant SET epoch=2 WHERE tenant_id=?", p.a[:])
	segmentSQL(t, p.iam, "UPDATE role_binding SET revoked_at=NULL WHERE tenant_id=?", p.a[:])
	p.get(t, keyA, "same", 404, 0)
	p.get(t, keyB, "same", 200, 7)
	if err := p.conn.Exec(t.Context(), "RENAME TABLE dmp_segment_definition_version TO offline"); err != nil {
		t.Fatal(err)
	}
	p.get(t, keyB, "same", 503, 0)
	if err := p.conn.Exec(t.Context(), "RENAME TABLE offline TO dmp_segment_definition_version"); err != nil {
		t.Fatal(err)
	}
}
func TestSegmentRestart(t *testing.T) {
	p := probeSegment(t)
	p.get(t, keyB, "same", 200, 7)
	p.get(t, keyA, "same", 404, 0)
	segmentSQL(t, p.iam, "DELETE FROM fence_release WHERE tenant_id=?", p.b[:])
	p.get(t, keyB, "same", 404, 0)
}
