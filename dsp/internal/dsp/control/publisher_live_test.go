//go:build draftlive && inventorylive

package control

import (
	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/ssp/synthetic"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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
