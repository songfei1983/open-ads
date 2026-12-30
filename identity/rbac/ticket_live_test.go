//go:build qualitylive && rbaclive && fencecheck

package rbac

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
)

func seedTicket(t *testing.T, f *Fence, id byte, kind, role string) Session {
	t.Helper()
	p := Principal{Tenant: ID{81}, Actor: ID{id}, Membership: ID{id}, Organization: ID{id}, Kind: kind, Epoch: 2}
	g := Binding{role, kind, p.Organization}
	run := func(q string, args ...any) { execute(t, f.identity, q, args...) }
	run("INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'test',?)", p.Tenant[:], p.Organization[:], kind)
	run("INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", p.Tenant[:], p.Actor[:])
	run("INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", p.Tenant[:], p.Membership[:], p.Actor[:], p.Organization[:])
	run("INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,?,?,?)", p.Tenant[:], p.Actor[:], p.Membership[:], role, kind, p.Organization[:])
	return Session{Subject: p, Grants: []Binding{g}, Expires: time.Now().Add(time.Minute)}
}

func TestTicketIAM(t *testing.T) {
	f := liveFence(t)
	tenant := ID{81}
	seedTicketFence(t, f, tenant)
	seedTicketFence(t, f, ID{82})
	reviewer := seedTicket(t, f, 11, "advertiser", "reviewer")
	media := seedTicket(t, f, 12, "publisher", "publisher_operator")
	ticket := ID{33}
	const decide = "quality.ticket.decide"
	const appeal = "quality.ticket.appeal"
	const closeAction = "quality.ticket.close"
	check := ticketCheck(t, f)
	grant := func(s Session, action string) {
		execute(t, f.identity, "INSERT INTO synthetic_ticket_grant(tenant_id,binding_id,ticket_id,action_key,epoch) VALUES (?,?,?,?,2)", tenant[:], s.Subject.Actor[:], ticket[:], action)
	}
	check(reviewer, ticket, decide, false)
	check(media, ticket, appeal, false)
	grant(reviewer, decide)
	grant(media, appeal)
	check(reviewer, ticket, decide, true)
	check(reviewer, ticket, closeAction, false)
	grant(reviewer, closeAction)
	check(reviewer, ticket, closeAction, true)
	check(media, ticket, appeal, true)
	check(media, ticket, "inventory.read", false)
	check(media, ID{34}, appeal, false)
	check(media, ticket, decide, false)
	bad := media
	bad.Expires = time.Now().Add(-time.Second)
	check(bad, ticket, appeal, false)
	bad = media
	bad.Subject.Service = true
	check(bad, ticket, appeal, false)
	bad = media
	bad.Subject.Tenant = ID{82}
	check(bad, ticket, appeal, false)
	bad = media
	bad.Grants = nil
	check(bad, ticket, appeal, false)
	bad = media
	bad.Grants = []Binding{{"publisher_operator", "publisher", ID{11}}}
	check(bad, ticket, appeal, false)
	execute(t, f.identity, "UPDATE synthetic_ticket_grant SET revoked_at=UTC_TIMESTAMP(6) WHERE action_key=?", appeal)
	check(media, ticket, appeal, false)
	execute(t, f.identity, "UPDATE role_binding SET revoked_at=UTC_TIMESTAMP(6) WHERE tenant_id=? AND id=?", tenant[:], reviewer.Subject.Actor[:])
	check(reviewer, ticket, decide, false)

	other := seedTicket(t, f, 13, "advertiser", "reviewer")
	grant(other, decide)
	check(other, ticket, decide, true)
	execute(t, f.identity, "UPDATE tenant SET epoch=3 WHERE tenant_id=?", tenant[:])
	check(other, ticket, decide, false)
	if err := f.Recover(t.Context(), tenant); err != nil {
		t.Fatal(err)
	}
	check(other, ticket, decide, false)
	other.Subject.Epoch = 3
	check(other, ticket, decide, false)
	execute(t, f.identity, "INSERT INTO synthetic_ticket_grant(tenant_id,binding_id,ticket_id,action_key,epoch) VALUES (?,?,?,?,3)", tenant[:], other.Subject.Actor[:], ticket[:], decide)
	check(other, ticket, decide, true)
}
func ticketCheck(t *testing.T, f *Fence) func(Session, ID, string, bool) {
	t.Helper()
	return func(s Session, id ID, action string, want bool) {
		t.Helper()
		key := uuid.NewString()
		access, err := f.NewCampaignAccess(map[string]Session{key: s})
		if err != nil {
			t.Fatal(err)
		}
		called := false
		err = access.Ticket(t.Context(), key, id, action, func(_ context.Context, tx *sql.Tx, p Principal) error {
			called = true
			if p.Actor != s.Subject.Actor || p.ReadGrant != s.Grants[0] || tx == nil {
				t.Fatal("wrong grant")
			}
			return nil
		})
		if called != want || (err == nil) != want {
			t.Fatalf("action %s want %v err %v", action, want, err)
		}
	}
}

func seedTicketFence(t *testing.T, f *Fence, tenant ID) {
	t.Helper()
	execute(t, f.identity, "INSERT INTO tenant VALUES (?,2)", tenant[:])
	execute(t, f.supply, "INSERT INTO tenant_fence VALUES (?,'supply',2)", tenant[:])
	execute(t, f.demand, "INSERT INTO tenant_fence VALUES (?,'demand',2)", tenant[:])
	if err := f.Recover(t.Context(), tenant); err != nil {
		t.Fatal(err)
	}
}
