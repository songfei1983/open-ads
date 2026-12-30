//go:build draftlive && inventorylive && consentlive && reportlive && projectionlive && financeprojection

package control

import (
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/songfei1983/open-ads/identity/projection"
)

func TestReportAdmission(t *testing.T) {
	p, pair := reportSources(t, false)
	plan := pair[0].d.plan
	srv, key := orderEndpoint(t, p, pair[0])
	db := authorityDB(t)
	pass := os.Getenv("RBAC_LIVE_PASSWORD")
	ctx := t.Context()
	calls := 0
	g, err := reportGate(t, db, srv, plan, key, pass, &calls)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(g)
	batch := orderBatch(t, p, plan)
	if g.Grant(ctx, batch) != nil || g.Send(ctx, batch) != nil || calls != 1 {
		t.Fatal("order grant")
	}
	var before string
	if err := db.QueryRowContext(ctx, "SELECT HEX(ticket) FROM synthetic_handoff WHERE state='delivered'").Scan(&before); err != nil {
		t.Fatal(err)
	}
	out := g.Measurement(deliveryID(plan.Campaign), func([]byte) error { t.Fatal("unexpected dispatch"); return nil })
	server := orderReceiver(t, out.ReportAdmission(p.supply, p.demand))
	check := func(code int, state, reason string) { checkReport(t, server, "/report", code, state, reason) }
	check(403, "unknown", "")
	if err := out.Grant(ctx, []byte("report/v1/USD/7d")); err != nil {
		t.Fatal(err)
	}
	checkReport(t, server, "/report?tenant=other", 403, "unknown", "")
	checkReport(t, orderReceiver(t, out.ReportAdmission(nil, p.demand)), "/report", 403, "unknown", "")
	check(202, "pending", "sequence")
	projectAdmission(t, p, plan)
	check(202, "pending", "event-time")
	if ok, err := g.Withdraw(ctx); err != nil || !ok {
		t.Fatal("withdraw", err)
	}
	check(403, "unknown", "")
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_handoff WHERE ticket<>UNHEX(?) OR state<>'delivered'", before).Scan(&n); err != nil || n != 0 {
		t.Fatal("handoff", err, n)
	}
	t.Log("no permission / sequence pending / event-time pending / withdrawn: empty bodies and zero new handoffs")
}

func projectAdmission(t *testing.T, p *workerProbe, plan DeliveryPlan) {
	for src, db := range map[string]*sql.DB{"ssp": p.supply, "dsp": p.demand} {
		q, err := projection.New(db, deliveryID(plan.Tenant), src, os.Getenv("PROJECTION_CH"), os.Getenv("RBAC_LIVE_PASSWORD"))
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if err := q.Step(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func checkReport(t *testing.T, server *httptest.Server, path string, code int, state, reason string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "GET", server.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(res.Body)
	if res.Body.Close() != nil || err != nil || len(data) != 0 || res.StatusCode != code || res.Header.Get("Report-State") != state || res.Header.Get("Report-Reason") != reason {
		t.Fatal("unexpected admission", res.StatusCode, res.Header.Get("Report-State"))
	}
}
