//go:build draftlive && inventorylive

package control

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/ssp/synthetic"
)

func (c deliveryCase) publishSlot(t *testing.T, p *workerProbe, sessions map[string]rbac.Session) func(string, string, string, int) {
	t.Helper()
	plan := c.d.plan
	other := sessions[c.media]
	id := rbac.ID{39}
	other.Subject.Actor, other.Subject.Organization, other.Subject.Membership = id, id, id
	other.Grants = []rbac.Binding{{Role: "publisher_operator", Scope: "publisher", Target: id}}
	h, err := synthetic.Inventory(p.iam, p.supply, p.demand, plan.Tenant, map[string]rbac.Session{c.media: sessions[c.media], c.other: other})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	path := "/admin/v2/publishers/" + deliveryID(plan.Publisher) + "/placements/" + deliveryID(plan.Placement)
	call := func(token, method, suffix string, want int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path+suffix, strings.NewReader(`{"version":1}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer closeResource(res.Body)
		if res.StatusCode != want {
			t.Fatalf("inventory %s %s got=%d want=%d", method, suffix, res.StatusCode, want)
		}
	}
	call(c.other, "GET", "", 404)
	call(c.other, "POST", "/publish", 404)
	call(c.media, "GET", "", 200)
	call(c.media, "POST", "/publish", 202)
	call(c.media, "POST", "/publish", 202)
	var n int
	err = p.supply.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM synthetic_placement_publish WHERE tenant_id=? AND publisher_id=? AND placement_id=? AND actor_id=? AND epoch=? AND expected_version=1`, plan.Tenant[:], plan.Publisher[:], plan.Placement[:], plan.Publisher[:], plan.Epoch).Scan(&n)
	if err != nil || n != 1 {
		t.Fatalf("publication receipts=%d err=%v", n, err)
	}
	return call
}

// Do not advertise a partial projection if inventory setup fails. Provision
// is a bootstrap operation, so a duplicate must not replace a live slot.
func verifyProvisionFailures(t *testing.T, p *workerProbe, plan DeliveryPlan, f *mediaFlow) {
	t.Helper()
	ctx := t.Context()
	cache := f.cache
	provision := func(ctx context.Context, r synthetic.Route) error {
		return synthetic.Provision(ctx, p.supply, cache.Address, cache.Password, f.key, r)
	}
	if provision(ctx, synthetic.Route{Tenant: "invalid"}) == nil || synthetic.Flush(ctx, p.supply, "invalid", cache.Address, cache.Password) == nil {
		t.Fatal("invalid tenant accepted")
	}
	r := synthetic.Route{Win: true, Tenant: deliveryID(plan.Tenant), Publisher: deliveryID(plan.Publisher), Placement: deliveryID(plan.Placement)}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := provision(cancelled, r); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled provisioning: %v", err)
	}
	var dbErr *mysql.MySQLError
	if err := provision(ctx, r); !errors.As(err, &dbErr) || dbErr.Number != 1062 {
		t.Fatalf("duplicate publisher: %v", err)
	}
	r.Tenant = deliveryID(rbac.ID{99})
	draftSQL(t, p.supply, "CREATE TRIGGER reject_site BEFORE INSERT ON property FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='site failure'")
	err := provision(ctx, r)
	draftSQL(t, p.supply, "DROP TRIGGER reject_site")
	if !errors.As(err, &dbErr) || dbErr.Number != 1644 {
		t.Fatalf("site failure: %v", err)
	}
	var active int
	err = p.supply.QueryRowContext(ctx, `SELECT COUNT(*) FROM publisher WHERE tenant_id=UNHEX(?) AND status='active'`, r.Tenant).Scan(&active)
	if err != nil || active != 0 {
		t.Fatalf("active publishers after failure=%d err=%v", active, err)
	}
	f.payable(t, p, plan, "delivered")
}
