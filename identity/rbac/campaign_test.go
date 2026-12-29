package rbac

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestCampaignScope(t *testing.T) {
	p := sessionForTest().Subject
	p.Kind = "advertiser"
	s := sessionForTest()
	s.Subject = p
	s.Grants = []Binding{{"advertiser_operator", "advertiser", p.Organization}}
	key := uuid.NewString()
	f, a, b := stubFence(t)
	a.release, b.epoch = 2, 2
	// The stub authority supplies the current epoch as the SELECT result.
	access, err := f.NewCampaignAccess(map[string]Session{key: s})
	if err != nil {
		t.Fatal(err)
	}
	check := func(token string, id ID, action string, want error) {
		t.Helper()
		called := false
		err := access.Do(t.Context(), token, id, action, func(_ context.Context, _ *sql.Tx, got Principal) error {
			called = true
			if got.Tenant != p.Tenant || got.Actor != p.Actor {
				t.Fatal("identity mismatch")
			}
			return nil
		})
		if !errors.Is(err, want) || called != (want == nil) {
			t.Fatal(action, err, want)
		}
	}
	check("", p.Organization, "order.read", ErrUnauthenticated)
	check(key, ID{9}, "order.create", ErrHidden)
	check(key, p.Organization, "campaign.publish", ErrHidden)
	if err := f.Recover(t.Context(), p.Tenant); err != nil {
		t.Fatal(err)
	}
	check(key, p.Organization, "order.create", nil)
	check(key, p.Organization, "order.read", nil)
	a.failQuery = true
	check(key, p.Organization, "order.read", ErrUnavailable)
}

func TestInventoryGrant(t *testing.T) {
	s := sessionForTest()
	p := s.Subject
	s.Grants = []Binding{{"publisher_operator", "publisher", p.Organization}}
	key := uuid.NewString()
	f, _, _ := stubFence(t)
	if err := f.Recover(t.Context(), p.Tenant); err != nil {
		t.Fatal(err)
	}
	a, err := f.NewCampaignAccess(map[string]Session{key: s})
	if err != nil {
		t.Fatal(err)
	}
	use := func(context.Context, *sql.Tx, Principal) error { return nil }
	if err := a.Inventory(t.Context(), key, p.Organization, "inventory.publish", use); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(a.Inventory(t.Context(), key, p.Organization, "order.read", use), ErrHidden) {
		t.Fatal("wrong action")
	}
	if !errors.Is(a.Inventory(t.Context(), key, ID{9}, "inventory.read", use), ErrHidden) {
		t.Fatal("wrong publisher")
	}
}
