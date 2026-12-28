//go:build rbaclive

package rbac

import (
	"database/sql"
	"encoding/json"
	"github.com/google/uuid"
	"testing"
)

func TestLiveCreate(t *testing.T) {
	db, run := liveDB(t)
	s := sessionForTest()
	s.Subject.Tenant = ID{80}
	p := s.Subject
	s.Grants = []Binding{{"tenant_admin", "tenant", p.Tenant}}
	run("INSERT INTO tenant VALUES (?,2)", p.Tenant[:])
	run("INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'A','publisher')", p.Tenant[:], p.Organization[:])
	run("INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", p.Tenant[:], p.Actor[:])
	run("INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", p.Tenant[:], p.Membership[:], p.Actor[:], p.Organization[:])
	run("INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'tenant_admin','tenant',?)", p.Tenant[:], p.Membership[:], p.Membership[:], p.Tenant[:])
	token, key := uuid.NewString(), uuid.NewString()
	h, err := NewSyntheticHandler(db, map[string]Session{token: s})
	if err != nil {
		t.Fatal(err)
	}
	const body = `{"name":"child","kind":"agency"}`
	run("CREATE TRIGGER reject_creation BEFORE INSERT ON audit_event FOR EACH ROW SIGNAL SQLSTATE '45000'")
	postResource(t, h, token, "organizations", key, body, 503)
	run("DROP TRIGGER reject_creation")
	checkCreation(t, db, p, 1, 0, 0)
	first := postResource(t, h, token, "organizations", key, body, 201)
	repeat := postResource(t, h, token, "organizations", key, `{"kind":"agency","name":"child"}`, 201)
	if first.Body.String() != repeat.Body.String() {
		t.Fatal("non-idempotent replay")
	}
	postResource(t, h, token, "organizations", key, `{"name":"different","kind":"agency"}`, 409)
	var row record
	if err := json.Unmarshal(first.Body.Bytes(), &row); err != nil {
		t.Fatal(err)
	}
	member := `{"organization_id":"` + row.ID.String() + `","principal_id":"` + uuid.UUID(p.Actor).String() + `"}`
	postResource(t, h, token, "memberships", key, member, 409)
	postResource(t, h, token, "memberships", uuid.NewString(), member, 201)
	postResource(t, h, token, "memberships", uuid.NewString(), member, 404)
	postResource(t, h, token, "organizations", uuid.NewString(), `{"name":"x","kind":"agency","parent_id":"`+uuid.NewString()+`"}`, 404)
	checkCreation(t, db, p, 2, 2, 2)
	run("UPDATE tenant SET epoch=epoch+1 WHERE tenant_id=?", p.Tenant[:])
	postResource(t, h, token, "organizations", key, body, 403)
}

func checkCreation(t *testing.T, db *sql.DB, p Principal, orgs, receipts, audits int) {
	t.Helper()
	var o, r, a, b int
	err := db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM organization WHERE tenant_id=?),
 (SELECT count(*) FROM creation_receipt WHERE tenant_id=?),(SELECT count(*) FROM audit_event WHERE tenant_id=? AND actor_id=? AND outcome='allow' AND change_kind='create'),
 (SELECT count(*) FROM role_binding WHERE tenant_id=?)`, p.Tenant[:], p.Tenant[:], p.Tenant[:], p.Actor[:], p.Tenant[:]).Scan(&o, &r, &a, &b)
	if err != nil || o != orgs || r != receipts || a != audits || b != 1 {
		t.Fatalf("creation state %d %d %d %d %v", o, r, a, b, err)
	}
}
