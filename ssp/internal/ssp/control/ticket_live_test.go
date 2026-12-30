//go:build qualitylive && inventorylive

package control

import (
	"errors"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
)

func ticketSessions(t *testing.T, p *inventoryProbe, id quality.Ref) *rbac.CampaignAccess {
	t.Helper()
	sessions := map[string]rbac.Session{}
	adv := rbac.ID{22}
	run := func(q string, args ...any) { inventorySQL(t, p.iam, q, args...) }
	run("INSERT INTO organization(tenant_id,id,name,kind) VALUES (?,?,'buyer','advertiser')", p.a[:], adv[:])
	for i, key := range []string{parentID, policyID, resourceID} {
		a := rbac.ID{byte(30 + i)}
		subject := rbac.Principal{Tenant: p.a, Actor: a, Membership: a, Organization: adv, Epoch: 1, Kind: "advertiser"}
		role := "reviewer"
		if i == 1 {
			subject.Actor = rbac.ID{4}
			subject.Membership = rbac.ID{5}
			subject.Organization = rbac.ID(parentKey)
			subject.Kind = "publisher"
			role = "publisher_operator"
		} else {
			run("INSERT INTO principal(tenant_id,id,kind) VALUES (?,?,'human')", p.a[:], a[:])
			run("INSERT INTO membership(tenant_id,id,principal_id,organization_id) VALUES (?,?,?,?)", p.a[:], a[:], a[:], adv[:])
			run("INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) VALUES (?,?,?,'reviewer','advertiser',?)", p.a[:], a[:], a[:], adv[:])
		}
		action := []string{"quality.ticket.decide", "quality.ticket.appeal", "quality.ticket.close"}[i]
		run("INSERT INTO synthetic_ticket_grant(tenant_id,binding_id,ticket_id,action_key,epoch) VALUES (?,?,?,?,1)", p.a[:], subject.Membership[:], id[:], action)
		sessions[key] = rbac.Session{Subject: subject, Grants: []rbac.Binding{{Role: role, Scope: subject.Kind, Target: subject.Organization}}, Expires: time.Now().Add(time.Minute)}
	}
	expired := sessions[parentID]
	expired.Expires = time.Now().Add(-time.Minute)
	sessions["expired-synthetic-credential-000001"] = expired
	f, err := rbac.NewFence(p.iam, p.supply, p.demand)
	if err != nil {
		t.Fatal(err)
	}
	access, err := f.NewCampaignAccess(sessions)
	if err != nil {
		t.Fatal(err)
	}
	return access
}

func TestTicketSupply(t *testing.T) {
	p := probeInventory(t)
	id := quality.Ref{41}
	adv := rbac.ID{22}
	for _, tenant := range []rbac.ID{p.a, p.b} {
		p.seed(t, tenant, "same")
		inventorySQL(t, p.supply, "INSERT INTO synthetic_ticket SELECT tenant_id,?,property_id,publisher_id,?,'source',1,2,1 FROM property WHERE tenant_id=?", id[:], adv[:], tenant[:])
	}
	access := ticketSessions(t, p, id)
	check := func(key string, c quality.Transition, want uint64) {
		t.Helper()
		got, err := quality.ApplyTicket(t.Context(), access, key, id, c)
		if got != want || (err == nil) != (want != 0) {
			t.Fatalf("stage %d got %d want %d err %v", c.To, got, want, err)
		}
	}
	decide := quality.Transition{Version: 1, To: quality.Decided, Result: quality.Block, Key: quality.Ref{1}, Evidence: quality.Ref{2}}
	appeal := quality.Transition{Version: 2, To: quality.Appealed, Result: quality.Review, Key: quality.Ref{2}, Evidence: quality.Ref{3}}
	closeCase := quality.Transition{Version: 3, To: quality.Closed, Result: quality.Allow, Key: quality.Ref{3}, Evidence: quality.Ref{4}}
	check(parentID, quality.Transition{}, 0)
	verifyTicketFailure(t, p, access, id, decide)
	check(policyID, decide, 0)
	check(policyID, appeal, 0)
	check(parentID, decide, 2)
	check(parentID, decide, 2)
	bad := decide
	bad.Evidence[0]++
	check(parentID, bad, 0)
	inventorySQL(t, p.supply, "UPDATE property SET status='draft' WHERE tenant_id=?", p.a[:])
	check(policyID, appeal, 0)
	inventorySQL(t, p.supply, "UPDATE property SET status='active' WHERE tenant_id=?", p.a[:])
	check(policyID, appeal, 3)
	check(resourceID, closeCase, 4)
	check(parentID, decide, 2)
	inventorySQL(t, p.iam, "UPDATE synthetic_ticket_grant SET revoked_at=UTC_TIMESTAMP(6) WHERE tenant_id=? AND ticket_id=?", p.a[:], id[:])
	check(parentID, decide, 0)
	var count int
	err := p.supply.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM synthetic_ticket_action WHERE tenant_id=? AND ticket_id=? AND epoch=1", p.a[:], id[:]).Scan(&count)
	if err != nil || count != 3 {
		t.Fatal("audit", count, err)
	}
	err = p.supply.QueryRowContext(t.Context(), "SELECT version FROM synthetic_ticket WHERE tenant_id=? AND ticket_id=?", p.b[:], id[:]).Scan(&count)
	if err != nil || count != 1 {
		t.Fatal("foreign ticket changed")
	}
}

func verifyTicketFailure(t *testing.T, p *inventoryProbe, access *rbac.CampaignAccess, id quality.Ref, cmd quality.Transition) {
	t.Helper()
	var before int
	if err := p.supply.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM synthetic_ticket_action").Scan(&before); err != nil {
		t.Fatal(err)
	}
	other := quality.Ref{42}
	buyer := rbac.ID{88}
	inventorySQL(t, p.supply, "INSERT INTO synthetic_ticket SELECT tenant_id,?,property_id,publisher_id,?,'source',1,2,1 FROM property WHERE tenant_id=?", other[:], buyer[:], p.a[:])
	inventorySQL(t, p.iam, "INSERT INTO synthetic_ticket_grant SELECT tenant_id,binding_id,?,action_key,epoch,NULL FROM synthetic_ticket_grant WHERE tenant_id=? AND ticket_id=?", other[:], p.a[:], id[:])
	if _, err := quality.ApplyTicket(t.Context(), access, parentID, other, cmd); !errors.Is(err, rbac.ErrHidden) {
		t.Fatal("wrong owner", err)
	}
	inventorySQL(t, p.supply, "CREATE TRIGGER fail_receipt AFTER INSERT ON synthetic_ticket_action FOR EACH ROW FOLLOWS ticket_step SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='receipt unavailable'")
	if _, err := quality.ApplyTicket(t.Context(), access, parentID, id, cmd); !errors.Is(err, rbac.ErrUnavailable) {
		t.Fatal("audit failure", err)
	}
	inventorySQL(t, p.supply, "DROP TRIGGER fail_receipt")
	var version, count, total int
	err := p.supply.QueryRowContext(t.Context(), "SELECT version,(SELECT COUNT(*) FROM synthetic_ticket_action WHERE tenant_id=? AND ticket_id=?),(SELECT COUNT(*) FROM synthetic_ticket_action) FROM synthetic_ticket WHERE tenant_id=? AND ticket_id=?", p.a[:], id[:], p.a[:], id[:]).Scan(&version, &count, &total)
	if err != nil || version != 1 || count != 0 || total != before {
		t.Fatal("rollback", version, count, err)
	}
}
