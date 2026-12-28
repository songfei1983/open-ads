//go:build rbaclive

package rbac

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
)

func TestLiveOrganization(t *testing.T) {
	db, run := liveDB(t)
	a, b, svc := sessionForTest(), sessionForTest(), sessionForTest()
	b.Subject.Tenant = ID{9}
	svc.Subject.Actor, svc.Subject.Membership, svc.Subject.Service = ID{6}, ID{6}, true
	for i, s := range []Session{a, b} {
		p := s.Subject
		run("INSERT INTO tenant VALUES (?,2)", p.Tenant[:])
		run("INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,?,'publisher')", p.Tenant[:], p.Organization[:], []string{"only-A", "only-B"}[i])
	}
	for _, s := range []Session{a, b, svc} {
		p := s.Subject
		kind := "human"
		if p.Service {
			kind = "service"
		}
		run("INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,?)", p.Tenant[:], p.Actor[:], kind)
		run("INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", p.Tenant[:], p.Membership[:], p.Actor[:], p.Organization[:])
		run("INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'readonly','organization',?)", p.Tenant[:], p.Actor[:], p.Membership[:], p.Organization[:])
	}
	ta, tb, ts := uuid.NewString(), uuid.NewString(), uuid.NewString()
	h, err := NewSyntheticHandler(db, map[string]Session{ta: a, tb: b, ts: svc})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(h)
	defer server.Close()
	check := liveCheck(t, server, a, b)
	check(ta, 200, "only-A")
	check(tb, 200, "only-B")
	check(ts, 404, "not_found")
	run("INSERT INTO service_account(tenant_id,principal_id) VALUES (?,?)", svc.Subject.Tenant[:], svc.Subject.Actor[:])
	check(ts, 200, "only-A")
	run("UPDATE service_account SET revoked_at=NOW()")
	check(ts, 404, "not_found")
	for _, table := range []string{"role_binding", "membership", "principal"} {
		run("UPDATE "+table+" SET revoked_at=NOW() WHERE tenant_id=?", a.Subject.Tenant[:])
		check(ta, 404, "not_found")
		check(tb, 200, "only-B")
		// Restore only the disposable fixture to isolate the next predicate.
		run("UPDATE "+table+" SET revoked_at=NULL WHERE tenant_id=?", a.Subject.Tenant[:])
	}
	run("UPDATE tenant SET epoch=epoch+1 WHERE tenant_id=?", a.Subject.Tenant[:])
	check(ta, 404, "not_found")
	check(tb, 200, "only-B")
}

func liveCheck(t *testing.T, server *httptest.Server, a, b Session) func(string, int, string) {
	return func(token string, status int, body string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+"/admin/v2/organizations/"+uuid.UUID(a.Subject.Organization).String(), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Actor", "forged")
		req.Header.Set("X-Tenant-ID", uuid.UUID(b.Subject.Tenant).String())
		resp, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(resp.Body)
		if closeErr := resp.Body.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if err != nil || resp.StatusCode != status || !strings.Contains(string(data), body) || strings.Contains(string(data), token) {
			t.Fatalf("status %d expected %d", resp.StatusCode, status)
		}
	}
}

func liveDB(t *testing.T) (*sql.DB, func(string, ...any)) {
	addr := os.Getenv("RBAC_LIVE_ADDR")
	if !strings.HasPrefix(addr, "127.0.0.1:") || os.Getenv("RBAC_LIVE_PASSWORD") == "" {
		t.Fatal("isolated test database required")
	}
	cfg := mysql.NewConfig()
	cfg.User, cfg.Passwd, cfg.Net, cfg.Addr, cfg.DBName = "probe", os.Getenv("RBAC_LIVE_PASSWORD"), "tcp", addr, "iam"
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
