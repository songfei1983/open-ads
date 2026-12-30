//go:build consentlive && reportlive && draftlive && inventorylive

package control

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dmp/synthetic"
)

// Only this closed, quiescent two-impression fixture is supported.
func metricInput(t *testing.T, p *workerProbe, plan DeliveryPlan) []byte {
	t.Helper()
	var clicked, purchased time.Time
	var ref []byte
	var count, clicks, cost, net int64
	ctx := t.Context()
	err := p.supply.QueryRowContext(ctx, `SELECT COUNT(*),COUNT(c.click_ref),MAX(c.click_ref),MAX(c.clicked_at)
 FROM ssp_delivery_event i LEFT JOIN ssp_click c ON i.tenant_id=c.tenant_id AND i.source_event_key=c.impression_key
 WHERE i.tenant_id=? AND i.publisher_id=? AND i.creative_id=? AND i.dsp_id=? AND i.event_type='impression' AND i.schema_version=1 AND i.currency='USD'`, plan.Tenant[:], plan.Publisher[:], plan.Asset[:], plan.Seat[:]).Scan(&count, &clicks, &ref, &clicked)
	if err != nil || count != 2 || clicks != 1 {
		t.Fatal("unexpected inventory")
	}
	err = p.demand.QueryRowContext(ctx, `SELECT SUM(amount_micros) FROM advertiser_spend_ledger WHERE tenant_id=? AND advertiser_id=? AND campaign_id=? AND currency='USD'`, plan.Tenant[:], plan.Advertiser[:], plan.Campaign[:]).Scan(&cost)
	if err != nil {
		t.Fatal(err)
	}
	err = p.demand.QueryRowContext(ctx, `SELECT purchased_at,gross_micros-refunded_micros FROM dsp_conversion WHERE tenant_id=? AND advertiser_id=? AND click_ref=? AND currency='USD' ORDER BY event_version DESC LIMIT 1`, plan.Tenant[:], plan.Advertiser[:], ref).Scan(&purchased, &net)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Appendf(nil, "1\t1\tUSD\t%d\t%d\t%d\t%d\t%d\n", count, clicks, cost, net, purchased.Sub(clicked).Microseconds())
}

func verifyMeasurement(t *testing.T, p *workerProbe, plan DeliveryPlan, gate *synthetic.Attribution, db *sql.DB) (*synthetic.Attribution, []byte) {
	t.Helper()
	ctx := t.Context()
	body := metricInput(t, p, plan)
	dest := os.Getenv("REPORT_CH")
	if !regexp.MustCompile("^[0-9a-f]{64}$").MatchString(dest) {
		t.Fatal("missing isolated sink")
	}
	attempts := 0
	out := gate.Measurement(deliveryID(plan.Campaign), func(data []byte) error {
		attempts++
		cmd := exec.CommandContext(ctx, "docker", "exec", "-i", dest, "sh", "-c", `clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --query "INSERT INTO metrics FORMAT TSV"`)
		cmd.Stdin = bytes.NewReader(data)
		return cmd.Run()
	})
	if out.Send(ctx, body) == nil || attempts != 0 {
		t.Fatal("order grant accepted")
	}
	if err := out.Grant(ctx, body); err != nil {
		t.Fatal(err)
	}
	other := gate.Measurement("other", func([]byte) error { attempts++; return nil })
	if other.Send(ctx, body) == nil || out.Send(ctx, append(body, ' ')) == nil || attempts != 0 {
		t.Fatal("wrong campaign or digest")
	}
	if out.Grant(ctx, body) == nil || gate.Measurement("nil", nil).Send(ctx, body) == nil {
		t.Fatal("grant replaced or nil sink admitted")
	}
	if err := out.Send(ctx, body); err != nil {
		t.Fatal(err)
	}
	if out.Send(ctx, body) == nil || attempts != 1 {
		t.Fatal("duplicate measurement")
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_handoff WHERE tenant=? AND state='delivered'", deliveryID(plan.Tenant)).Scan(&n); err != nil || n != 2 {
		t.Fatal("expected distinct deliveries")
	}
	return out, body
}

func verifyWithdrawal(t *testing.T, p *workerProbe, plan DeliveryPlan, db *sql.DB, gate, out *synthetic.Attribution, batch, body []byte) {
	t.Helper()
	ctx := t.Context()
	order, err := gate.Prepare(ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	measurement, err := out.Prepare(ctx, body)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if done, err := gate.Withdraw(ctx); err != nil || !done {
			t.Fatalf("withdrawal not confirmed: %v", err)
		}
	}
	if order(ctx) == nil || measurement(ctx) == nil {
		t.Fatal("old admission finalized")
	}
	for g, b := range map[*synthetic.Attribution][]byte{gate: batch, out: body} {
		if _, err := g.Prepare(ctx, b); err == nil || g.Send(ctx, b) == nil || g.Grant(ctx, b) == nil {
			t.Fatal("denied scope reopened")
		}
	}
	checkRetained(t, p, plan, db)
}

func checkRetained(t *testing.T, p *workerProbe, plan DeliveryPlan, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	var n int
	err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM synthetic_consent c JOIN synthetic_handoff h USING(tenant,subject_ref)
 WHERE c.tenant=? AND denied=1 AND deny_epoch=2 AND scope_bytes IS NULL AND measurement_bytes IS NULL
 AND expires_at IS NULL AND measurement_until IS NULL AND h.state='delivered'`, deliveryID(plan.Tenant)).Scan(&n)
	if err != nil || n != 2 {
		t.Fatal("missing fence or delivery history")
	}
	for db, q := range map[*sql.DB]string{p.demand: "SELECT SUM(amount_micros) FROM advertiser_spend_ledger WHERE tenant_id=?", p.supply: "SELECT SUM(amount_micros) FROM publisher_payable_ledger WHERE tenant_id=?"} {
		if err := db.QueryRowContext(ctx, q, plan.Tenant[:]).Scan(&n); err != nil || n != 2000 {
			t.Fatal("ledger changed")
		}
	}
	t.Log("withdrawal epoch=2 delivered=2 spend=2000 payable=2000")
}
