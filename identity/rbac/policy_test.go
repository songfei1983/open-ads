package rbac

import (
	"context"
	"errors"
	"testing"
)

func TestMatrix(t *testing.T) {
	cases := []struct {
		role, kind, scope string
		actions           []string
	}{
		{"tenant_admin", "agency", "tenant", []string{"organization.read", "organization.manage", "membership.read", "membership.manage", "binding.read", "binding.manage", "segment.version.read"}},
		{"agency_operator", "agency", "advertiser", []string{"order.read", "order.create", "creative.upload", "campaign.publish"}},
		{"advertiser_operator", "advertiser", "advertiser", []string{"order.read", "order.create", "creative.upload", "campaign.publish"}},
		{"publisher_operator", "publisher", "publisher", []string{"inventory.read", "inventory.publish"}},
		{"finance", "advertiser", "organization", []string{"ledger.read", "ledger.export", "payment.request", "payment.approve"}},
		{"reviewer", "advertiser", "advertiser", []string{"creative.review"}},
		{"readonly", "publisher", "organization", []string{"organization.read"}},
	}
	for _, c := range cases {
		p := Principal{Tenant: ID{1}, Actor: ID{2}, Membership: ID{3}, Organization: ID{4}, Kind: c.kind, Epoch: 1}
		target := p.Organization
		if c.scope == "tenant" {
			target = p.Tenant
		}
		if c.role == "agency_operator" {
			target = ID{5}
		}
		for _, action := range c.actions {
			g := Binding{Role: c.role, Scope: c.scope, Target: target}
			if !Eligible(p, g, c.scope, target, action) {
				t.Fatal(c.role, action)
			}
			if Eligible(p, g, c.scope, ID{9}, action) || Eligible(p, g, "other", target, action) || Eligible(p, g, c.scope, target, "unknown") {
				t.Fatal("scope bypass")
			}
		}
	}
}

type fixture struct {
	p                Principal
	row              Organization
	authErr, readErr error
}

func (f fixture) Resolve(context.Context) (Principal, error) { return f.p, f.authErr }
func (f fixture) Lookup(_ context.Context, _ Principal, _ ID) (Organization, error) {
	return f.row, f.readErr
}
func TestRead(t *testing.T) {
	p := Principal{Tenant: ID{1}, Actor: ID{2}, Membership: ID{3}, Organization: ID{4}, Kind: "publisher", Epoch: 2, ReadGrant: Binding{"readonly", "organization", ID{4}}}
	if _, err := NewReader(fixture{p: p}, nil).Get(t.Context(), ID{5}); !errors.Is(err, ErrHidden) {
		t.Fatal("outside grant")
	}
	row := Organization{Tenant: p.Tenant, ID: p.Organization, Version: 1}
	for _, tc := range []struct {
		f    fixture
		want error
	}{
		{fixture{p: p, row: row}, nil},
		{fixture{}, ErrUnauthenticated},
		{fixture{authErr: ErrUnauthenticated}, ErrUnauthenticated},
		{fixture{authErr: errors.New("secret")}, ErrUnavailable},
		{fixture{p: p, readErr: errors.New("secret")}, ErrUnavailable},
		{fixture{p: p, readErr: ErrHidden}, ErrHidden},
		{fixture{p: p, row: Organization{Tenant: ID{8}, ID: row.ID}}, ErrHidden},
		{fixture{p: p, row: Organization{Tenant: p.Tenant, ID: ID{8}}}, ErrHidden},
	} {
		result, err := NewReader(tc.f, tc.f).Get(t.Context(), row.ID)
		if !errors.Is(err, tc.want) || (err != nil && result != (Organization{})) || (err == nil && result != row) {
			t.Fatal("unexpected visibility", err)
		}
	}
}

func TestDenied(t *testing.T) {
	p := Principal{Tenant: ID{1}, Actor: ID{2}, Membership: ID{3}, Organization: ID{4}, Kind: "publisher", Epoch: 1}
	for _, c := range []struct {
		grant  Binding
		action string
	}{
		{Binding{"tenant_admin", "tenant", ID{1}}, "payment.approve"},
		{Binding{"finance", "organization", ID{4}}, "creative.review"},
		{Binding{"publisher_operator", "publisher", ID{4}}, "order.read"},
		{Binding{"publisher_operator", "publisher", ID{5}}, "inventory.read"},
		{Binding{"agency_operator", "advertiser", ID{4}}, "order.read"},
		{Binding{"unknown", "publisher", ID{4}}, "inventory.read"},
	} {
		if Eligible(p, c.grant, c.grant.Scope, c.grant.Target, c.action) {
			t.Fatal("unexpected grant", c.action)
		}
	}
	if _, err := (SQLRepository{}).Lookup(t.Context(), p, ID{1}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("missing dependency")
	}
}
