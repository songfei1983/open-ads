//go:build draftlive && inventorylive && consentlive && reportlive && projectionlive && financeprojection

package control

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dmp/synthetic"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/conversion"
	"github.com/songfei1983/open-ads/identity/projection"
	"github.com/songfei1983/open-ads/identity/watermark"
	"github.com/songfei1983/open-ads/identity/watermark/cohort"
)

type pairedFixture struct {
	p                  *workerProbe
	src                cohort.Sources
	click              [16]byte
	grant, measurement *synthetic.Attribution
	plan               DeliveryPlan
	batch              []byte
}

func TestPairedAdmission(t *testing.T) {
	// Isolated connection clocks fix click at +1s and purchase/refund receipt
	// at +2s. Authentication and both sealing connections retain real UTC.
	start := time.Now().UTC().Truncate(24 * time.Hour).Add(-8 * 24 * time.Hour)
	p, pair, late := reportAt(t, true, start)
	db := authorityDB(t)
	a := newPaired(t, p, pair[0], db, start, cohort.Week)
	b := newPaired(t, p, pair[1], db, start, cohort.Week-time.Microsecond)
	if a.click == b.click {
		t.Fatal("tenant click collision")
	}
	for _, f := range []*pairedFixture{a, b} {
		if err := f.grant.Send(t.Context(), f.batch); err != nil {
			t.Fatal(err)
		}
		verifyRevenue(t, p, f.plan, hex.EncodeToString(f.click[:]), 5000)
		if f == a {
			f.check(t, 3, 3, 204, "delivery-disabled")
		} else {
			f.check(t, 3, 3, 202, "maturity")
		}
	}
	checkReport(t, orderReceiver(t, a.measurement.PairedAdmission(b.src, b.src.Manifest.Pin(3, 3))), "/report", 403, "unknown", "")
	ctx := t.Context()
	pin := a.src.Manifest.Pin(3, 3)
	stale := deliverAggregate(t, a, b, db)
	late[0]()
	if stale(ctx) == nil || a.src.Check(ctx, pin) == watermark.Confirmed {
		t.Fatal("stale snapshot")
	}
	if _, err := a.measurement.PreparePaired(ctx, a.src); err == nil {
		t.Fatal("stale report")
	}
	a.check(t, 3, 3, 202, "seal")
	b.check(t, 3, 3, 202, "maturity")
	a.advanceSSP(t)
	a.check(t, 3, 3, 202, "seal")
	a.check(t, 4, 3, 204, "delivery-disabled")
	a.check(t, 4, 4, 403, "")
	if _, err := a.measurement.PreparePaired(ctx, a.src); err == nil {
		t.Fatal("old grant on resealed data")
	}
	checkEraseBoundary(t, db, a)
	if _, err := a.measurement.PreparePaired(ctx, a.src); err == nil {
		t.Fatal("revoked measurement")
	}
	a.check(t, 4, 3, 403, "")
	b.check(t, 3, 3, 202, "maturity")
	var n, delivered int
	if err := db.QueryRowContext(t.Context(), "SELECT COUNT(*),SUM(state='delivered') FROM synthetic_handoff").Scan(&n, &delivered); err != nil || n != 3 || delivered != 3 {
		t.Fatal("unexpected report handoff", err, n)
	}
	t.Log("A 7d ready 204; B 7d-1us pending 202; A/B isolated; late click resealed; revoked A; B stable; one internal aggregate, no HTTP body")
}

func deliverAggregate(t *testing.T, a, b *pairedFixture, db *sql.DB) func(context.Context) error {
	t.Helper()
	ctx := t.Context()
	missing := a.grant.Measurement(deliveryID(a.plan.Campaign), nil)
	if _, err := missing.PreparePaired(ctx, a.src); err == nil {
		t.Fatal("missing receiver")
	}
	for _, bad := range []cohort.Sources{b.src, {Manifest: a.src.Manifest}} {
		if _, err := a.measurement.PreparePaired(ctx, bad); err == nil {
			t.Fatal("wrong scope or missing source")
		}
	}
	if _, err := b.measurement.PreparePaired(ctx, b.src); err == nil {
		t.Fatal("premature delivery")
	}
	recover := lostReceiver(t, a, b, db)
	send, err := a.measurement.PreparePaired(ctx, a.src)
	if err != nil {
		t.Fatal(err)
	}
	if send(ctx) == nil {
		t.Fatal("lost reply acknowledged")
	}
	recover(send)
	return send
}

func newPaired(t *testing.T, p *workerProbe, c deliveryCase, db *sql.DB, start time.Time, observation time.Duration) *pairedFixture {
	t.Helper()
	plan := c.d.plan
	var orders [3]conversion.Purchase
	if err := json.Unmarshal(orderBatch(t, p, plan), &orders); err != nil {
		t.Fatal(err)
	}
	orders[2] = orders[1]
	orders[2].Version = 3
	body, err := json.Marshal(orders)
	if err != nil {
		t.Fatal(err)
	}
	m := cohort.Manifest{Tenant: plan.Tenant, Publisher: plan.Publisher, Placement: plan.Placement, Seat: plan.Seat, Creative: plan.Asset, Advertiser: plan.Advertiser, Campaign: plan.Campaign, Line: plan.Line, Start: start, Observation: observation, Click: orders[0].PurchasedAt.UTC(), Batch: sha256.Sum256(body)}
	f := &pairedFixture{p: p, plan: plan, batch: body, src: cohort.Sources{Supply: p.supply, Demand: p.demand, Manifest: m}}
	if n, err := hex.Decode(f.click[:], []byte(orders[0].Click)); err != nil || n != 16 {
		t.Fatal("click binding")
	}
	srv, key := orderOn(t, draftClockDB(t, "RBAC_DEMAND_ADDR", "dsp_db", start.Add(2*time.Second)), c)
	send := func(in []byte) error {
		if sha256.Sum256(in) != m.Batch {
			return errors.New("wrong batch")
		}
		f.revise(t, srv, key, orders)
		return nil
	}
	ctx := t.Context()
	f.grant, err = synthetic.NewAttribution(ctx, db, os.Getenv("DELIVERY_ADDR"), os.Getenv("RBAC_LIVE_PASSWORD"), deliveryID(plan.Tenant), deliveryID(plan.Advertiser), send)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { closeResource(f.grant) })
	if err = f.grant.Grant(ctx, body); err != nil {
		t.Fatal(err)
	}
	f.measurement = f.grant.Measurement(deliveryID(plan.Campaign), func([]byte) error { t.Fatal("unconfigured receiver"); return nil })
	f.check(t, 3, 2, 403, "")
	binding := synthetic.PairedBinding(m)
	if f.grant.Send(ctx, binding[:]) == nil {
		t.Fatal("order grant accepted measurement binding")
	}
	if _, err := f.grant.Measurement(deliveryID(plan.Campaign), nil).Prepare(ctx, binding[:]); err == nil {
		t.Fatal("measurement without receiver")
	}
	if err = f.measurement.GrantPaired(ctx, m); err != nil {
		t.Fatal(err)
	}
	if f.measurement.Send(ctx, []byte("0.5\t0.002\t2.6\n")) == nil {
		t.Fatal("wrong digest")
	}
	return f
}

func (f *pairedFixture) check(t *testing.T, s, d uint64, code int, reason string) {
	t.Helper()
	state := "pending"
	if code == 204 {
		state = "ready"
	}
	if code == 403 {
		state = "unknown"
	}
	h := f.measurement.PairedAdmission(f.src, f.src.Manifest.Pin(s, d))
	checkReport(t, orderReceiver(t, h), "/report", code, state, reason)
}

func (f *pairedFixture) revise(t *testing.T, srv *httptest.Server, key [32]byte, orders [3]conversion.Purchase) {
	t.Helper()
	ctx := t.Context()
	m := f.src.Manifest
	prior := m.Pin(3, 2)
	for _, o := range orders[:2] {
		postOrder(t, srv, f.plan, key, o, 202)
	}
	f.drain(t, "ssp", 3)

	if m.Close(ctx, f.p.demand, prior.Demand, f.click) == nil {
		t.Fatal("unconfirmed order sealed")
	}
	f.drain(t, "dsp", 2)
	f.check(t, 3, 2, 202, "seal")
	wrong := f.click
	wrong[0] ^= 1
	if m.Close(ctx, f.p.supply, prior.Supply, wrong) == nil {
		t.Fatal("wrong click sealed")
	}
	if err := m.Close(ctx, f.p.supply, prior.Supply, f.click); err != nil {
		t.Fatal("supply", err)
	}
	f.check(t, 3, 2, 202, "seal")
	if err := m.Close(ctx, f.p.demand, prior.Demand, f.click); err != nil {
		t.Fatal("demand", err)
	}
	wrongEnd := prior.Demand
	wrongEnd.End = wrongEnd.End.Add(time.Microsecond)
	if m.Close(ctx, f.p.demand, wrongEnd, f.click) == nil {
		t.Fatal("extended source interval")
	}
	if f.src.Check(ctx, prior) != watermark.Confirmed {
		t.Fatal("missing pair")
	}
	during := f.src
	during.Supply = &betweenReads{Reader: f.p.supply, change: func() { postOrder(t, srv, f.plan, key, orders[2], 202) }}
	if during.Check(ctx, prior) != watermark.Pending {
		t.Fatal("mid-read revision missed")
	}
	if f.src.Check(ctx, prior) != watermark.Pending {
		t.Fatal("old seal survived")
	}
	revised := m.Pin(3, 3)
	if m.Close(ctx, f.p.demand, prior.Demand, f.click) == nil {
		t.Fatal("old revision accepted")
	}
	if err := m.Close(ctx, f.p.demand, revised.Demand, f.click); err != nil {
		t.Fatal("revision", err)
	}
	if f.src.Check(ctx, prior) != watermark.Pending || f.src.Check(ctx, revised) != watermark.Confirmed {
		t.Fatal("revision-only fence")
	}
	t.Log("DSP revision 2 -> 3 at unchanged tail 2; old pair rejected")
}

func (f *pairedFixture) advanceSSP(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	m := f.src.Manifest
	revised := m.Pin(4, 3)
	if m.Close(ctx, f.p.supply, revised.Supply, f.click) == nil {
		t.Fatal("late click sealed before ack")
	}
	f.drain(t, "ssp", 1)
	if err := m.Close(ctx, f.p.supply, revised.Supply, f.click); err != nil {
		t.Fatal(err)
	}
}

func (f *pairedFixture) drain(t *testing.T, src string, count int) {
	t.Helper()
	db := f.p.supply
	if src == "dsp" {
		db = f.p.demand
	}
	q, err := projection.New(db, deliveryID(f.plan.Tenant), src, os.Getenv("PROJECTION_CH"), os.Getenv("RBAC_LIVE_PASSWORD"))
	if err != nil {
		t.Fatal(err)
	}
	for range count {
		if err := q.Step(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

// The second supply query starts after both first-pass seals have been read.
// All results still come from the real SQL primary.
type betweenReads struct {
	watermark.Reader
	calls  int
	change func()
}

func (b *betweenReads) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	b.calls++
	if b.calls == 2 {
		b.change()
	}
	return b.Reader.QueryRowContext(ctx, query, args...)
}

func (f *pairedFixture) withdrawDuringRead(t *testing.T) {
	t.Helper()
	during := f.src
	done := make(chan bool, 1)
	during.Supply = &betweenReads{Reader: f.p.supply, change: func() {
		drained, err := f.grant.Withdraw(t.Context())
		done <- drained && err == nil
	}}
	h := f.measurement.PairedAdmission(during, during.Manifest.Pin(4, 3))
	checkReport(t, orderReceiver(t, h), "/report", 403, "unknown", "")
	select {
	case ok := <-done:
		if !ok {
			t.Fatal("withdrawal failed")
		}
	default:
		t.Fatal("missing in-flight withdrawal")
	}
}

func lostReceiver(t *testing.T, a, b *pairedFixture, db *sql.DB) func(func(context.Context) error) {
	t.Helper()
	ctx := t.Context()
	id := os.Getenv("PAIRED_RECEIVER")
	if !regexp.MustCompile("^[a-f0-9]{64}$").MatchString(id) {
		t.Fatal("isolated receiver required")
	}
	var wrong atomic.Bool
	srv := orderReceiver(t, receiptHandler(id, &wrong))
	cert := srv.Client().Transport.(*http.Transport).TLSClientConfig.Certificates[0]
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	if _, _, err := a.measurement.PairedReceipt(b.src.Manifest, port, srv.Certificate(), cert); err == nil {
		t.Fatal("foreign scope")
	}
	if _, _, err := a.measurement.PairedReceipt(a.src.Manifest, port, nil, cert); err == nil {
		t.Fatal("unpinned receiver")
	}
	ticket, get, err := a.measurement.PairedReceipt(a.src.Manifest, port, srv.Certificate(), cert)
	if err != nil || get(ctx) == nil {
		t.Fatal("missing receipt accepted", err)
	}
	attempts := 0
	a.measurement = a.grant.Measurement(deliveryID(a.plan.Campaign), func(data []byte) error {
		attempts++
		if string(data) != "0.5\t0.002\t2.5\n" {
			t.Fatal("unexpected aggregate")
		}
		crashAfterWrite(ctx, t, receiptHash(ticket), data)
		return errors.New("lost acknowledgment")
	})
	return func(send func(context.Context) error) {
		checkForeign(ctx, t, b, srv)
		wrong.Store(true)
		if get(ctx) == nil {
			t.Fatal("wrong receipt accepted")
		}
		checkExpiry(ctx, t, db, ticket, send, &attempts)
		wrong.Store(false)
		for range 2 {
			if err := get(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if send(ctx) == nil || attempts != 1 {
			t.Fatal("resent after receipt")
		}
		t.Log("lost ack: sending through expiry, one insert, two GET confirmations")
	}
}

func receiptHandler(id string, wrong *atomic.Bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || !regexp.MustCompile("^/[a-f0-9]{64}$").MatchString(r.RequestURI) {
			w.WriteHeader(403)
			return
		}
		ticket := r.RequestURI[1:]
		row, err := exec.CommandContext(r.Context(), "docker", "exec", id, "sh", "-c", `clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --query "SELECT * FROM paired_metrics LIMIT 2 FORMAT TSV"`).Output()
		if err != nil || string(row) != receiptHash(ticket)+"\t0.5\t0.002\t2.5\n" {
			w.WriteHeader(404)
			return
		}
		if wrong.Load() {
			ticket = fmt.Sprintf("%064d", 0)
		}
		w.Header().Set("X-Receipt-ID", ticket)
		w.WriteHeader(204)
	})
}

func checkExpiry(ctx context.Context, t *testing.T, db *sql.DB, ticket string, send func(context.Context) error, attempts *int) {
	t.Helper()

	var wait int64
	if err := db.QueryRowContext(ctx, "SELECT TIMESTAMPDIFF(MICROSECOND,UTC_TIMESTAMP(6),deadline) FROM synthetic_handoff WHERE ticket=UNHEX(?) AND state='sending'", ticket).Scan(&wait); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Duration(wait)*time.Microsecond + time.Millisecond)
	if send(ctx) == nil || *attempts != 1 {
		t.Fatal("expired claim replay")
	}
	var expired bool
	if err := db.QueryRowContext(ctx, "SELECT deadline<=UTC_TIMESTAMP(6) FROM synthetic_handoff WHERE ticket=UNHEX(?) AND state='sending'", ticket).Scan(&expired); err != nil || !expired {
		t.Fatal("missing expired pending row", err)
	}

}
func receiptHash(ticket string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(ticket))) }
func checkForeign(ctx context.Context, t *testing.T, b *pairedFixture, srv *httptest.Server) {
	t.Helper()
	cert := srv.Client().Transport.(*http.Transport).TLSClientConfig.Certificates[0]
	id, _, err := b.measurement.PairedReceipt(b.src.Manifest, srv.Listener.Addr().(*net.TCPAddr).Port, srv.Certificate(), cert)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", srv.URL+"/"+id, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Body.Close() != nil || resp.StatusCode != 404 {
		t.Fatal("cross-tenant receipt")
	}
}

// Capture the authority-owned resource before withdrawal clears the grant.
// A queued task does not prove that an adapter has erased the aggregate.
func checkEraseBoundary(t *testing.T, db *sql.DB, a *pairedFixture) {
	t.Helper()
	ctx := t.Context()
	tenant := deliveryID(a.plan.Tenant)
	var subject, scope string
	var epoch int64
	if err := db.QueryRowContext(ctx, `SELECT subject_ref,measurement_scope,deny_epoch FROM synthetic_consent WHERE tenant=? AND measurement_bytes IS NOT NULL`, tenant).Scan(&subject, &scope, &epoch); err != nil {
		t.Fatal(err)
	}
	a.withdrawDuringRead(t)
	var total, matched int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*),SUM(tenant=? AND subject_ref=? AND scope_digest=? AND deny_epoch=? AND state='pending' AND receipt IS NULL AND claim_id IS NULL AND paired_state='delivered' AND paired_hash=SHA2(LOWER(HEX(paired_ticket)),256)) FROM synthetic_withdrawal_task WHERE action='erase_metrics'`, tenant, subject, scope, epoch+1).Scan(&total, &matched); err != nil || total != 1 || matched != 1 {
		t.Fatal("unexpected pending erase scope", err)
	}
	plan := a.plan
	var count, cost int
	if err := a.p.demand.QueryRowContext(ctx, "SELECT COUNT(*),SUM(amount_micros) FROM advertiser_spend_ledger WHERE tenant_id=? AND campaign_id=? AND currency='USD'", plan.Tenant[:], plan.Campaign[:]).Scan(&count, &cost); err != nil || count != 2 || cost != 2000 {
		t.Fatal("spend changed", err)
	}
	t.Log("A pending erase matched pre-deny scope, no B task, spend unchanged")
}

// The child receives only the row digest and canonical aggregate over stdin.
// It blocks after ClickHouse commits, before emitting any delivery receipt.
func TestPairedWriterProcess(t *testing.T) {
	if os.Getenv("PAIRED_CHILD") != "yes" {
		return
	}
	id := os.Getenv("PAIRED_RECEIVER")
	if !regexp.MustCompile("^[a-f0-9]{64}$").MatchString(id) {
		t.Fatal("bad receiver")
	}
	info, err := exec.CommandContext(t.Context(), "docker", "inspect", "--format", `{{.HostConfig.NetworkMode}} {{index .Config.Labels "openads.withdrawal"}}`, id).Output()
	if err != nil || string(info) != "none isolated-paired-v1\n" {
		t.Fatal("untrusted sink")
	}
	const body = "0.5\t0.002\t2.5\n"
	row := make([]byte, 65+len(body))
	if _, err := io.ReadFull(os.Stdin, row); err != nil || !regexp.MustCompile("^[a-f0-9]{64}$").Match(row[:64]) || string(row[64:]) != "\t"+body {
		t.Fatal("invalid row")
	}
	cmd := exec.CommandContext(t.Context(), "docker", "exec", "-i", id, "sh", "-c", `clickhouse-client --user probe --password "$CLICKHOUSE_PASSWORD" --query "INSERT INTO paired_metrics FORMAT TSV"`)
	cmd.Stdin = bytes.NewReader(row)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	fmt.Print("committed")
	if _, err = io.Copy(io.Discard, os.Stdin); err != nil {
		t.Error(err)
	}
}

func crashAfterWrite(ctx context.Context, t *testing.T, key string, data []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPairedWriterProcess$")
	cmd.Env = []string{"PAIRED_CHILD=yes"}
	for _, name := range []string{"PAIRED_RECEIVER", "HOME", "PATH", "TMPDIR", "DOCKER_CONFIG", "DOCKER_HOST", "DOCKER_CONTEXT"} {
		if v, ok := os.LookupEnv(name); ok {
			cmd.Env = append(cmd.Env, name+"="+v)
		}
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := in.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Error(err)
		}
	}()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if _, err = in.Write(append([]byte(key+"\t"), data...)); err != nil {
		t.Fatal(err)
	}
	marker := make([]byte, len("committed"))
	if _, err = io.ReadFull(out, marker); err != nil || string(marker) != "committed" {
		t.Fatal("missing post-insert barrier", err)
	}
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err == nil || cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
		t.Fatal("child survived")
	}
	t.Log("isolated writer killed at post-insert barrier")
}
