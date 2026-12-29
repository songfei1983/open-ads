//go:build rbaclive

package rbac

import (
	"errors"
	"testing"
)

func TestLiveDecision(t *testing.T) {
	db, run := liveDB(t)
	p, users, keys := seedRevocation(t, run, ID{95})
	for _, key := range keys[:2] {
		s := users[key]
		s.Grants = append(s.Grants, Binding{"finance", "organization", p.Organization})
		users[key] = s
		run("INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'finance','organization',?)", p.Tenant[:], IDBytes(s.Subject.Actor[0]+10), s.Subject.Membership[:], p.Organization[:])
	}
	store, err := NewSyntheticDecisions(db, users)
	if err != nil {
		t.Fatal(err)
	}
	intent := Decision{ID: ID{6}, Organization: p.Organization, Version: 1, Digest: [32]byte{3}}
	ctx := t.Context()
	expect := func(got, want error) {
		t.Helper()
		if !errors.Is(got, want) {
			t.Fatalf("%v want %v", got, want)
		}
	}
	expect(store.Propose(ctx, keys[2], intent), ErrHidden)
	expect(store.Propose(ctx, keys[0], intent), nil)
	expect(store.Propose(ctx, keys[0], intent), nil)
	expect(store.Approve(ctx, keys[0], intent), ErrHidden)
	changed := intent
	changed.Digest[0]++
	expect(store.Approve(ctx, keys[1], changed), ErrHidden)
	run("UPDATE role_binding SET revoked_at=NOW() WHERE tenant_id=? AND membership_id=? AND role_name='finance'", p.Tenant[:], IDBytes(1))
	expect(store.Approve(ctx, keys[1], intent), ErrHidden)
	run("UPDATE role_binding SET revoked_at=NULL WHERE tenant_id=? AND membership_id=? AND role_name='finance'", p.Tenant[:], IDBytes(1))
	run("CREATE TRIGGER reject_decision BEFORE INSERT ON audit_event FOR EACH ROW SIGNAL SQLSTATE '45000'")
	expect(store.Approve(ctx, keys[1], intent), ErrUnavailable)
	run("DROP TRIGGER reject_decision")
	expect(store.Approve(ctx, keys[1], intent), nil)
	expect(store.Approve(ctx, keys[1], intent), nil)
	var count int
	err = db.QueryRowContext(ctx, "SELECT count(*) FROM audit_event WHERE tenant_id=? AND resource_type='payment_decision' AND outcome='allow'", p.Tenant[:]).Scan(&count)
	if err != nil || count != 2 {
		t.Fatal(err, count)
	}
	run("UPDATE tenant SET epoch=epoch+1 WHERE tenant_id=?", p.Tenant[:])
	expect(store.Approve(ctx, keys[1], intent), ErrHidden)
}
