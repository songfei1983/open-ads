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

func TestLiveRevocation(t *testing.T) {
	db, run := liveDB(t)
	p, credentials, keys := seedRevocation(t, run, ID{20})
	h, err := NewSyntheticHandler(db, credentials)
	if err != nil {
		t.Fatal(err)
	}
	submit := func(i int, version string) int {
		t.Helper()
		req := httptest.NewRequestWithContext(t.Context(), "DELETE", "/admin/v2/role-bindings/"+uuid.UUID(p.Actor).String(), nil)
		req.Header.Set("Authorization", "Bearer "+keys[i])
		req.Header.Set("X-Actor", "forged")
		req.Header.Set("If-Match", version)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	vote := func(i int, version string, want int) {
		if code := submit(i, version); code != want {
			t.Fatalf("vote status %d want %d", code, want)
		}
	}
	vote(2, "\"1\"", 404)
	vote(0, "\"2\"", 412)
	vote(0, "\"1\"", 202)
	vote(0, "\"1\"", 409)
	run("UPDATE membership SET revoked_at=NOW() WHERE tenant_id=? AND id=?", p.Tenant[:], IDBytes(1))
	vote(1, "\"1\"", 404)
	run("UPDATE membership SET revoked_at=NULL WHERE tenant_id=? AND id=?", p.Tenant[:], IDBytes(1))
	run("CREATE TRIGGER deny_audit BEFORE INSERT ON audit_event FOR EACH ROW SIGNAL SQLSTATE '45000'")
	vote(1, "\"1\"", 503)
	run("DROP TRIGGER deny_audit")
	verifyRevocation(t, db, p, 2, 1)
	raceConfirm(t, submit)
	verifyRevocation(t, db, p, 3, 2)
	vote(1, "\"1\"", 404)
}

func verifyRevocation(t *testing.T, db *sql.DB, p Principal, epoch, version int) {
	t.Helper()
	var gotEpoch, gotVersion, count int
	err := db.QueryRowContext(t.Context(), `SELECT t.epoch,b.version,(SELECT count(DISTINCT a.actor_id) FROM audit_event a
 WHERE a.tenant_id=t.tenant_id AND a.resource_id=b.id AND a.actor_id IN (?,?))
 FROM tenant t JOIN role_binding b ON b.tenant_id=t.tenant_id WHERE t.tenant_id=? AND b.id=?`, IDBytes(1), IDBytes(2), p.Tenant[:], p.Actor[:]).Scan(&gotEpoch, &gotVersion, &count)
	if err != nil || gotEpoch != epoch || gotVersion != version || count != version {
		t.Fatalf("state %v %d %d %d", err, gotEpoch, gotVersion, count)
	}
}
func IDBytes(n byte) []byte { id := ID{n}; return id[:] }

func raceConfirm(t *testing.T, submit func(int, string) int) {
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- submit(1, "\"1\"") }()
	}
	a, b := <-results, <-results
	if min(a, b) != 204 || max(a, b) != 404 {
		t.Fatalf("concurrent confirmation %d %d", a, b)
	}
}

func seedRevocation(t *testing.T, run func(string, ...any), tenant ID) (Principal, map[string]Session, []string) {
	t.Helper()
	p := sessionForTest().Subject
	p.Tenant = tenant
	run("INSERT INTO tenant VALUES (?,2)", p.Tenant[:])
	run("INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'A','publisher')", p.Tenant[:], p.Organization[:])
	credentials := map[string]Session{}
	keys := []string{uuid.NewString(), uuid.NewString(), uuid.NewString()}
	for i, key := range keys {
		p.Actor, p.Membership = ID{byte(i + 1)}, ID{byte(i + 1)}
		run("INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", p.Tenant[:], p.Actor[:])
		run("INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", p.Tenant[:], p.Membership[:], p.Actor[:], p.Organization[:])
		grant := Binding{"tenant_admin", "tenant", p.Tenant}
		if i == 2 {
			grant = Binding{"readonly", "organization", p.Organization}
		}
		run("INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,?,?,?)", p.Tenant[:], p.Actor[:], p.Membership[:], grant.Role, grant.Scope, grant.Target[:])
		credentials[key] = Session{Subject: p, Grants: []Binding{grant}, Expires: sessionForTest().Expires}
	}
	return p, credentials, keys
}
