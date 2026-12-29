//go:build consolelive

package main

import (
	"database/sql"
	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/identity/rbac"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func liveDB(t *testing.T) (*sql.DB, func(string, ...any)) {
	return liveDatabase(t, "RBAC_LIVE_ADDR", "iam")
}
func liveDatabase(t *testing.T, env, name string) (*sql.DB, func(string, ...any)) {
	addr := os.Getenv(env)
	if !strings.HasPrefix(addr, "127.0.0.1:") || os.Getenv("RBAC_LIVE_PASSWORD") == "" {
		t.Fatal("isolated test database required")
	}
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr, cfg.DBName = "probe", os.Getenv("RBAC_LIVE_PASSWORD"), "tcp", addr, name
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	run := func(q string, args ...any) {
		if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	return db, run
}

func TestSyntheticConsoleLive(t *testing.T) {
	db, run := liveDB(t)
	people := []rbac.Session{browserPerson(1), browserPerson(9)}
	for i, s := range people {
		p := s.Subject
		run("INSERT INTO tenant VALUES (?,2)", p.Tenant[:])
		run("INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,?,'publisher')", p.Tenant[:], p.Organization[:], []string{"only-A", "only-B"}[i])
		run("INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", p.Tenant[:], p.Actor[:])
		run("INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", p.Tenant[:], p.Membership[:], p.Actor[:], p.Organization[:])
		run("INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'readonly','organization',?)", p.Tenant[:], p.Actor[:], p.Membership[:], p.Organization[:])
	}
	srv := httptest.NewUnstartedServer(nil)
	defer srv.Close()
	c, keys, err := newSyntheticConsole(srv.Listener.Addr().String(), db, people)
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = c
	srv.StartTLS()
	a, b := browserClient{srv: srv}, browserClient{srv: srv}
	a.post(t, "/session", keys[0], 204)
	b.post(t, "/session", keys[1], 204)
	const path = "/organization"
	if !strings.Contains(a.post(t, path, "", 200), "only-A") || !strings.Contains(b.post(t, path, "", 200), "only-B") {
		t.Fatal("wrong tenant")
	}
	forged := a
	forged.csrf = b.csrf
	forged.post(t, path, "", 403)
	run("UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id=?", people[0].Subject.Tenant[:])
	a.post(t, path, "", 404)
	b.post(t, path, "", 200)
}
