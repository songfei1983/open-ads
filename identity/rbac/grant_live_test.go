//go:build rbaclive

package rbac

import (
	"github.com/google/uuid"
	"testing"
)

func TestLiveGrant(t *testing.T) {
	db, run := liveDB(t)
	p, users, keys := seedRevocation(t, run, ID{90})
	h, err := NewSyntheticHandler(db, users)
	if err != nil {
		t.Fatal(err)
	}
	body := func(member ID, role string) string {
		return `{"membership_id":"` + uuid.UUID(member).String() + `","role":"` + role + `","scope_type":"organization","scope_id":"` + uuid.UUID(p.Organization).String() + `"}`
	}
	key := uuid.NewString()
	submit := func(i int, content string, status int) {
		postResource(t, h, keys[i], "role-bindings", key, content, status)
	}
	finance := body(p.Membership, "finance")
	submit(2, finance, 403)
	submit(0, body(ID{1}, "finance"), 403)
	submit(0, body(ID{8}, "finance"), 404)
	submit(0, finance, 202)
	submit(0, finance, 409)
	submit(1, body(p.Membership, "readonly"), 409)
	run("UPDATE grant_request SET expires_at=UTC_TIMESTAMP(6) WHERE tenant_id=?", p.Tenant[:])
	submit(1, finance, 409)
	key = uuid.NewString()
	submit(0, finance, 202)
	run("CREATE TRIGGER deny_grant BEFORE INSERT ON audit_event FOR EACH ROW SIGNAL SQLSTATE '45000'")
	submit(1, finance, 503)
	run("DROP TRIGGER deny_grant")
	submit(1, finance, 201)
	submit(1, finance, 403)
	var n int
	err = db.QueryRowContext(t.Context(), `SELECT count(*) FROM grant_request g JOIN role_binding b ON g.tenant_id=b.tenant_id AND g.binding_id=b.id JOIN tenant t ON t.tenant_id=b.tenant_id
 WHERE t.tenant_id=? AND b.role_name='finance' AND t.epoch=3 AND g.actor_id<>g.confirmed_by`, p.Tenant[:]).Scan(&n)
	if err != nil || n != 1 {
		t.Fatalf("grant state %d %v", n, err)
	}
}
