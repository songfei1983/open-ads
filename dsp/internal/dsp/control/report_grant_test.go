//go:build consentlive && reportlive && draftlive && inventorylive

package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dmp/synthetic"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/conversion"
)

func orderReceiver(t *testing.T, h http.Handler) *httptest.Server {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Minute), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	client, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(client)
	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	transport := srv.Client().Transport.(*http.Transport)
	transport.TLSClientConfig.Certificates = []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}
	return srv
}

func orderBatch(t *testing.T, p *workerProbe, plan DeliveryPlan) []byte {
	t.Helper()
	var ref string
	var clicked time.Time
	err := p.supply.QueryRowContext(t.Context(), `SELECT LOWER(HEX(c.click_ref)),c.clicked_at FROM ssp_click c JOIN ssp_delivery_event i ON i.tenant_id=c.tenant_id AND i.source_event_key=c.impression_key WHERE i.tenant_id=? AND i.publisher_id=? AND i.creative_id=? AND i.dsp_id=? AND i.event_type='impression'`, plan.Tenant[:], plan.Publisher[:], plan.Asset[:], plan.Seat[:]).Scan(&ref, &clicked)
	if err != nil {
		t.Fatal(err)
	}
	first := conversion.Purchase{OrderKey: strings.Repeat("b", 64), Version: 1, Click: ref, PurchasedAt: clicked.UTC(), Currency: "USD", Gross: 6000}
	second := first
	second.Version, second.Refunded = 2, 1000
	data, err := json.Marshal([2]conversion.Purchase{first, second})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestReportGrant(t *testing.T) {
	both := os.Getenv("REPORT_WITHDRAW") == "yes"
	p, pair := reportSources(t, both)
	if both {
		runReport(t, p, pair[1], true)
	}
	runReport(t, p, pair[0], false)
}
func runReport(t *testing.T, p *workerProbe, c deliveryCase, control bool) {
	srv, key := orderEndpoint(t, p, c)
	db := authorityDB(t)
	verifyReportGrant(t, p, c.d.plan, db, srv, key, os.Getenv("RBAC_LIVE_PASSWORD"), control)
}
func orderEndpoint(t *testing.T, p *workerProbe, c deliveryCase) (*httptest.Server, [32]byte) {
	return orderOn(t, p.demand, c)
}
func orderOn(t *testing.T, db *sql.DB, c deliveryCase) (*httptest.Server, [32]byte) {
	plan := c.d.plan
	var key [32]byte
	rand.Read(key[:])
	tenant, adv := deliveryID(plan.Tenant), deliveryID(plan.Advertiser)
	h, err := conversion.New(db, tenant, adv, hex.EncodeToString(key[:]))
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("POST "+conversion.Path, c.d.guarded(c.media, c.actor, h))
	return orderReceiver(t, mux), key
}

func authorityDB(t *testing.T) *sql.DB {
	t.Helper()
	pass, addr := os.Getenv("RBAC_LIVE_PASSWORD"), os.Getenv("REPORT_DB")
	if len(pass) != 48 || !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatal("isolated authority required")
	}
	db, err := sql.Open("mysql", "probe:"+pass+"@tcp("+addr+")/consent?parseTime=true")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeResource(db) })
	return db
}

func verifyReportGrant(t *testing.T, p *workerProbe, plan DeliveryPlan, db *sql.DB, srv *httptest.Server, key [32]byte, pass string, control bool) {
	t.Helper()
	ctx := t.Context()
	tenant := deliveryID(plan.Tenant)
	calls := 0
	gate, err := reportGate(t, db, srv, plan, key, pass, &calls)
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(gate)
	batch := orderBatch(t, p, plan)
	if gate.Send(ctx, batch) == nil || calls != 0 {
		t.Fatal("unlicensed send")
	}
	if err := gate.Grant(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if gate.Send(ctx, append(batch, ' ')) == nil || calls != 0 {
		t.Fatal("wrong digest")
	}
	if err := gate.Send(ctx, batch); err != nil {
		t.Fatal(err)
	}
	if gate.Send(ctx, batch) == nil || calls != 1 {
		t.Fatal("replayed batch")
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_handoff WHERE tenant=? AND state='delivered'", tenant).Scan(&n); err != nil || n != 1 {
		t.Fatal("missing handoff")
	}

	checkNet(t, p, plan)
	if control {
		return
	}
	out, body := verifyMeasurement(t, p, plan, gate, db)
	if os.Getenv("REPORT_WITHDRAW") == "yes" {
		verifyWithdrawal(t, p, plan, db, gate, out, batch, body)
		verifyUnlink(t, p, plan, db, gate, batch)
		rejectLateVersion(t, srv, plan, key, batch)
	}
	checkPending(t, db, pass, tenant)
}

func checkNet(t *testing.T, p *workerProbe, plan DeliveryPlan) {
	t.Helper()
	var ref []byte
	if err := p.supply.QueryRowContext(t.Context(), "SELECT click_ref FROM ssp_click WHERE tenant_id=?", plan.Tenant[:]).Scan(&ref); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := p.demand.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM dsp_conversion WHERE tenant_id=? AND advertiser_id=? AND click_ref=? AND currency='USD' AND gross_micros=6000 AND ((event_version=1 AND refunded_micros=0) OR (event_version=2 AND refunded_micros=1000))`, plan.Tenant[:], plan.Advertiser[:], ref).Scan(&n); err != nil || n != 2 {
		t.Fatal("signed order mismatch")
	}
	if err := p.demand.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM dsp_conversion WHERE tenant_id=?", plan.Tenant[:]).Scan(&n); err != nil || n != 2 {
		t.Fatal("unexpected orders")
	}
	t.Log("signed v1=6000 v2 cumulative refund=1000 net=5000 USD micros")
}

func checkPending(t *testing.T, db *sql.DB, pass, tenant string) {
	t.Helper()
	ctx := t.Context()
	addr := os.Getenv("DELIVERY_ADDR")
	if _, err := synthetic.NewAttribution(ctx, db, addr, pass, tenant, "invalid", nil); err == nil {
		t.Fatal("nil recipient")
	}
	calls := 0
	g, err := synthetic.NewAttribution(ctx, db, addr, pass, tenant, strings.Repeat("f", 32), func([]byte) error { calls++; return errors.New("unknown") })
	if err != nil {
		t.Fatal(err)
	}
	defer closeResource(g)
	out := g.Measurement(strings.Repeat("e", 32), func([]byte) error { calls++; return errors.New("unknown") })
	data := []byte("synthetic loss test")
	for i, gate := range []*synthetic.Attribution{g, out} {
		if gate.Grant(ctx, data) != nil || gate.Send(ctx, data) == nil || gate.Send(ctx, data) == nil || calls != i+1 {
			t.Fatal("pending replay")
		}
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_handoff WHERE tenant=? AND state='sending'", tenant).Scan(&n); err != nil || n != 2 {
		t.Fatal("unresolved handoff lost")
	}

	if os.Getenv("REPORT_WITHDRAW") == "yes" {
		verifyPendingDeny(t, db, tenant, g, out, data, &calls)
	}
}

func verifyPendingDeny(t *testing.T, db *sql.DB, tenant string, g, out *synthetic.Attribution, data []byte, calls *int) {
	t.Helper()
	ctx := t.Context()
	var n int
	if done, err := g.Withdraw(ctx); err != nil || done {
		t.Fatalf("unknown delivery drained: %v", err)
	}
	if g.Send(ctx, data) == nil || out.Send(ctx, data) == nil || *calls != 2 {
		t.Fatal("pending handoff reused")
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM synthetic_handoff WHERE tenant=? AND state='sending'", tenant).Scan(&n); err != nil || n != 2 {
		t.Fatal("pending handoff lost")
	}
	t.Log("pending=2 drained=false")
}

func reportGate(t *testing.T, db *sql.DB, srv *httptest.Server, plan DeliveryPlan, key [32]byte, pass string, calls *int) (*synthetic.Attribution, error) {
	tenant, adv := deliveryID(plan.Tenant), deliveryID(plan.Advertiser)
	ctx := t.Context()
	return synthetic.NewAttribution(ctx, db, os.Getenv("DELIVERY_ADDR"), pass, tenant, adv, func(body []byte) error {
		(*calls)++
		var orders [2]conversion.Purchase
		if err := json.Unmarshal(body, &orders); err != nil {
			return err
		}
		for _, o := range orders {
			postOrder(t, srv, plan, key, o, 202)
		}
		return nil
	})
}

func rejectLateVersion(t *testing.T, srv *httptest.Server, plan DeliveryPlan, key [32]byte, batch []byte) {
	if os.Getenv("LOSE_WITNESS") != "yes" {
		var versions [2]conversion.Purchase
		if err := json.Unmarshal(batch, &versions); err != nil {
			t.Fatal(err)
		}
		versions[1].Version = 3
		postOrder(t, srv, plan, key, versions[1], 503)
	}
}
