//go:build qualitylive && inventorylive

package control

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
)

// Build a new credential from fixed synthetic provisioning, never from an
// incoming command. Every access still has to pass live IAM and supply checks.
func (p *reviewProbe) reviewer(t *testing.T, actor, member byte, epoch uint64) *rbac.CampaignAccess {
	t.Helper()
	f, err := rbac.NewFence(p.iam, p.supply, p.demand)
	if err != nil {
		t.Fatal(err)
	}
	subject := rbac.Principal{Tenant: p.a, Actor: rbac.ID{actor}, Membership: rbac.ID{member}, Organization: rbac.ID{22}, Kind: "advertiser", Epoch: epoch}
	s := rbac.Session{Subject: subject, Grants: []rbac.Binding{{Role: "reviewer", Scope: "advertiser", Target: subject.Organization}}, Expires: time.Now().Add(time.Minute)}
	access, err := f.NewCampaignAccess(map[string]rbac.Session{parentID: s})
	if err != nil {
		t.Fatal(err)
	}
	return access
}

func (p *reviewProbe) allowDecision(t *testing.T, id quality.Ref, member byte, epoch uint64) {
	t.Helper()
	binding := rbac.ID{member}
	inventorySQL(t, p.iam, "INSERT INTO synthetic_ticket_grant(tenant_id,binding_id,ticket_id,action_key,epoch) VALUES (?,?,?,'quality.ticket.decide',?)", p.a[:], binding[:], id[:], epoch)
}

func (p *reviewProbe) deniedReceipt(t *testing.T, a *rbac.CampaignAccess, id quality.Ref, c quality.Transition) {
	t.Helper()
	v, err := quality.LookupTicketReceipt(t.Context(), a, parentID, id, c)
	if v != 0 || !errors.Is(err, rbac.ErrHidden) {
		t.Fatalf("unexpected receipt %d: %v", v, err)
	}
}

func TestTicketReceiptMatrix(t *testing.T) {
	p := seedReview(t, 64)
	p.deniedReceipt(t, p.access, p.id, p.cmd)
	p.checkRows(t, 0)
	if err := <-p.write(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*quality.Transition){
		"request":  func(c *quality.Transition) { c.Key[1]++ },
		"result":   func(c *quality.Transition) { c.Result = quality.Allow },
		"evidence": func(c *quality.Transition) { c.Evidence[1]++ },
		"version":  func(c *quality.Transition) { c.Version++ },
		"action":   func(c *quality.Transition) { c.To = quality.Closed; c.Version = 3 },
	} {
		t.Run(name, func(t *testing.T) {
			c := p.cmd
			change(&c)
			p.deniedReceipt(t, p.access, p.id, c)
			v, err := quality.ApplyTicket(t.Context(), p.access, parentID, p.id, c)
			if v != 0 || !errors.Is(err, rbac.ErrHidden) {
				t.Fatal(v, err)
			}
		})
	}
	other := seedReview(t, 65)
	other.deniedReceipt(t, other.access, other.id, p.cmd)
	other.checkRows(t, 0)
	q := quality.Ref{52}
	inventorySQL(t, p.supply, "INSERT INTO synthetic_ticket SELECT tenant_id,?,property_id,publisher_id,advertiser_id,evidence,rule_version,policy_version,1 FROM synthetic_ticket WHERE tenant_id=? AND ticket_id=?", q[:], p.a[:], p.id[:])
	p.allowDecision(t, q, 30, 1)
	p.deniedReceipt(t, p.access, q, p.cmd)
	p.checkPrincipals(t)
	p.checkRows(t, 1)
}

func (p *reviewProbe) checkConflict(t *testing.T, a *rbac.CampaignAccess) {
	t.Helper()
	// Establish that this alternate identity passes live IAM independently.
	err := a.Ticket(t.Context(), parentID, rbac.ID(p.id), "quality.ticket.decide", func(context.Context, *sql.Tx, rbac.Principal) error { return nil })
	if err != nil {
		t.Fatal("missing control grant", err)
	}
	p.deniedReceipt(t, a, p.id, p.cmd)
	v, err := quality.ApplyTicket(t.Context(), a, parentID, p.id, p.cmd)
	if v != 0 || !errors.Is(err, rbac.ErrHidden) {
		t.Fatalf("conflicting replay %d: %v", v, err)
	}
}

func (p *reviewProbe) checkPrincipals(t *testing.T) {
	t.Helper()
	p.allowDecision(t, p.id, 32, 1)
	p.checkConflict(t, p.reviewer(t, 32, 32, 1))
	member, actor := rbac.ID{34}, rbac.ID{30}
	inventorySQL(t, p.iam, "INSERT INTO membership(tenant_id,id,principal_id,organization_id) SELECT tenant_id,?,principal_id,organization_id FROM membership WHERE tenant_id=? AND id=?", member[:], p.a[:], actor[:])
	inventorySQL(t, p.iam, "INSERT INTO role_binding(tenant_id,id,membership_id,role_name,scope_type,scope_id) SELECT tenant_id,?,?,role_name,scope_type,scope_id FROM role_binding WHERE tenant_id=? AND id=?", member[:], member[:], p.a[:], actor[:])
	p.allowDecision(t, p.id, 34, 1)
	p.checkConflict(t, p.reviewer(t, 30, 34, 1))
}
