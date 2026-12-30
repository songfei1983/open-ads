//go:build projectionlive && financeprojection

package conversion

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"

	"strings"
	"testing"

	"github.com/songfei1983/open-ads/identity/projection"
)

func jointDB(t *testing.T, key, name string) *sql.DB {
	t.Helper()
	addr, pass := os.Getenv(key), os.Getenv("PROJECTION_PASSWORD")
	if !strings.HasPrefix(addr, "127.0.0.1:") || !strings.HasPrefix(os.Getenv("PROJECTION_CH"), "127.0.0.1:") || len(pass) != 48 || pass != os.Getenv("RBAC_LIVE_PASSWORD") {
		t.Fatal("isolated finance runner required")
	}
	db, err := sql.Open("mysql", "probe:"+pass+"@tcp("+addr+")/"+name+"?parseTime=true")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

func TestJointProjection(t *testing.T) {
	d := jointDB(t, "RBAC_DEMAND_ADDR", "dsp_db")
	s := jointDB(t, "RBAC_SUPPLY_ADDR", "ssp_db")
	pair := financeTenants(t, d)
	var purchase string
	for _, id := range pair {
		var entry, rev, imp string
		var correction int
		err := d.QueryRowContext(t.Context(), `SELECT HEX(b.entry_id),HEX(r.entry_id),r.amount_micros FROM advertiser_spend_ledger b JOIN advertiser_spend_ledger r ON b.tenant_id=r.tenant_id AND b.entry_id=r.reverses_entry_id WHERE b.tenant_id=UNHEX(?) AND b.amount_micros=60`, id).Scan(&entry, &rev, &correction)
		if err != nil || (correction != -20 && correction != -30) {
			t.Fatalf("linked correction %d %v", correction, err)
		}
		if err := s.QueryRowContext(t.Context(), "SELECT lower(hex(source_event_id)) FROM publisher_payable_ledger WHERE tenant_id=UNHEX(?) AND amount_micros=60", id).Scan(&imp); err != nil {
			t.Fatal(err)
		}
		p := liveStream(t, d, id)
		q, err := projection.New(s, id, "ssp", os.Getenv("PROJECTION_CH"), os.Getenv("PROJECTION_PASSWORD"))
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("ledger_snapshot=%x", sha256.Sum256(fmt.Appendf(nil, "%s/%s/%s/%s/60/%d", id, entry, rev, imp, correction)))
		switch os.Getenv("PROJECTION_PHASE") {
		case "before":
			post := liveSender(t, d, id)
			post(2, 400, 202)
			post(1, 0, 202)
			post(2, 400, 200)
			post(2, 500, 409)
			next(t, q)
			next(t, p)
			killRefundConsumer(t, d, id)
			checkCut(t, s, d, id, 0)
			continue
		case "sealed":
			verifyRestartSeal(t, d, id, id == pair[1])
			continue
		case "after":
			recoverCut(t, s, d, p, id)
			checkSeal(t, d, id)
		default:
			t.Fatal("invalid phase")
		}
		for _, stream := range []*projection.Projector{p, q} {
			if !errors.Is(stream.Step(t.Context()), sql.ErrNoRows) {
				t.Fatal("unexpected pending event")
			}
		}
		purchase = verifyJointRows(t, id, imp, purchase)

		scalar(t, d, "SELECT gross_micros-refunded_micros FROM dsp_conversion WHERE tenant_id=UNHEX(?) AND event_version=2", id, 5600)
		scalar(t, d, "SELECT SUM(amount_micros) FROM advertiser_spend_ledger WHERE tenant_id=UNHEX(?) AND entry_id IN (UNHEX('"+entry+"'),UNHEX('"+rev+"'))", id, 60+correction)

		t.Logf("payable=60 charge=60 correction=%d net=%d gross=6000 attribution_refund=-400", correction, 60+correction)
		if id == pair[0] {
			checkBadVersion(t, d, p, id)
			checkCut(t, s, d, id, 0)
		} else {
			checkLateRefund(t, d, p, id, purchase)
			checkHole(t, s, d, id)
		}
	}
}

func verifyJointRows(t *testing.T, id, imp, purchase string) string {
	t.Helper()
	where := " FROM synthetic_events WHERE tenant='" + id + "'"
	if queryCH(t, "SELECT count()"+where) != "3" || queryCH(t, "SELECT JSONExtractInt(payload,'amount_micros')"+where+" AND source='ssp' AND event_id='"+imp+"'") != "60" {
		t.Fatal("payable mismatch")
	}
	ref := queryCH(t, "SELECT event_id"+where+" AND source='dsp' AND JSONExtractInt(payload,'amount_micros')=6000")
	if len(ref) != 64 || (purchase != "" && ref != purchase) || queryCH(t, "SELECT JSONExtractInt(payload,'amount_micros')"+where+" AND source='dsp' AND JSONExtractString(payload,'conversion_event_id')='"+ref+"'") != "-400" {
		t.Fatal("refund mismatch")
	}

	return ref
}

func checkBadVersion(t *testing.T, d *sql.DB, p *projection.Projector, id string) {
	t.Helper()
	// Damage only a new analysis record after reconciling the valid prefix.
	liveSender(t, d, id)(3, 500, 202)
	execSQL(t, d, "UPDATE synthetic_event_outbox SET payload=JSON_SET(payload,'$.schema_version',2),digest=UNHEX(SHA2(payload,256)) WHERE seq=3 AND tenant_id=UNHEX(?)", id)
	for range 2 {
		if !errors.Is(p.Step(t.Context()), projection.ErrQuarantined) {
			t.Fatal("bad version advanced")
		}
	}
	scalar(t, d, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", id, 2)
	if queryCH(t, "SELECT count() FROM synthetic_raw WHERE tenant='"+id+"'") != "3" {
		t.Fatal("unexpected physical rows")
	}
}

func checkLateRefund(t *testing.T, d *sql.DB, p *projection.Projector, id, purchase string) {
	t.Helper()
	post := liveSender(t, d, id)
	a := orderAuthority{d, id}
	old := expectedSeal(id, 2, 2)
	post(3, 300, 409)
	if !a.current(t.Context(), old) {
		t.Fatal("rejected revision invalidated seal")
	}
	post(4, 1000, 202)
	if a.current(t.Context(), old) {
		t.Fatal("late refund kept seal")
	}
	partial := expectedSeal(id, 3, 3)
	if a.closeDay(t.Context(), partial) == nil {
		t.Fatal("sealed unconfirmed refund")
	}
	next(t, p)
	if a.closeDay(t.Context(), partial) == nil {
		t.Fatal("missing v3 sealed")
	}
	post(3, 800, 202)
	post(4, 1000, 200)
	revised := expectedSeal(id, 4, 3)
	if !errors.Is(p.Step(t.Context()), sql.ErrNoRows) {
		t.Fatal("retroactive refund duplicated")
	}
	scalar(t, d, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", id, 3)
	scalar(t, d, "SELECT gross_micros-refunded_micros FROM dsp_conversion WHERE tenant_id=UNHEX(?) AND event_version=4", id, 5000)
	for _, table := range []string{"synthetic_raw", "synthetic_events"} {
		if queryCH(t, "SELECT arraySort(groupArray(JSONExtractInt(payload,'amount_micros'))) FROM "+table+" WHERE tenant='"+id+"' AND source='dsp' AND JSONExtractString(payload,'conversion_event_id')='"+purchase+"'") != "[-600,-400]" {
			t.Fatal("late refund mismatch", table)
		}
	}
	if a.closeDay(t.Context(), old) == nil || a.closeDay(t.Context(), revised) != nil || !a.current(t.Context(), revised) {
		t.Fatal("re-seal")
	}
	t.Log("late cumulative refund=1000 deltas=-400,-600 net=5000 ack=3")
}

func financeTenants(t *testing.T, d *sql.DB) []string {
	t.Helper()
	var tenants string
	if err := d.QueryRowContext(t.Context(), "SELECT GROUP_CONCAT(DISTINCT LOWER(HEX(tenant_id)) ORDER BY tenant_id) FROM advertiser_spend_audit WHERE amount_micros IN (-20,-30)").Scan(&tenants); err != nil {
		t.Fatal(err)
	}
	pair := strings.Split(tenants, ",")
	if len(pair) != 2 {
		t.Fatal("missing finance tenants")
	}
	return pair
}

func recoverCut(t *testing.T, s, d *sql.DB, p *projection.Projector, id string) {
	t.Helper()
	verifyWindow(t, d, id, 1)
	checkCut(t, s, d, id, 0)
	next(t, p)
	verifyWindow(t, d, id, 2)
	checkCut(t, s, d, id, 2)
	checkCut(t, d, s, id, 0)
	t.Log("unconfirmed restart blocked then ssp=1 dsp=2 confirmed")
}
