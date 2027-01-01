//go:build frequencylive && consentlive && frequencybridge && budgetpair

package frequency

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	adapter "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/identity/requestauth"
	"github.com/songfei1983/open-ads/ssp/synthetic"
)

type invoice struct {
	c      *coordinator
	q      Request
	f      statement
	source string
	fault  func(context.Context, string) error
}
type invoices map[string]invoice

func (b invoices) SettleReservation(ctx context.Context, p lease.SettlementParams) error {
	x, ok := b[p.AuctionID]
	if !ok || !x.matches(p) {
		return lease.ErrInvalidSettlement
	}
	c := x.c
	want := c.demands(x.q, 7)
	r, e := c.reader.LoadReservation(ctx, p.ReservationID)
	if e != nil {
		return x.inspectMissing(ctx, p, want)
	}
	if !slices.Equal(want, p.Demands) || !maps.Equal(p.LeaseIDs, r.LeaseIDs) || r.ID != p.ReservationID {
		return lease.ErrInvalidSettlement
	}
	paid := r.Outcome == lease.OutcomeBillable && r.ActualMicros == 7 && !r.SettledAt.IsZero()
	if paid {
		r.Outcome = ""
		r.ActualMicros = 0
		r.SettledAt = time.Time{}
	}
	receipt := receiptHash(attemptKey{reservation: r.ID, hold: x.f.Hold}, r, want)
	if receipt == ([32]byte{}) {
		return lease.ErrInvalidSettlement
	}
	store, e := lease.NewSQLBudgetStore(c.db, p.TenantID)
	if e != nil {
		return e
	}
	p.OccurredAt = x.f.At
	fence := lease.ChargeFence{Hold: x.f.Hold, Fact: x.f.digest(), Receipt: receipt, Lookup: paid}
	if e = store.ChargeSynthetic(ctx, p, fence); e != nil {
		return e
	}
	return x.finish(ctx, r, p, paid)
}
func (x invoice) finish(ctx context.Context, r lease.Reservation, p lease.SettlementParams, paid bool) error {
	if x.fault != nil {
		if err := x.fault(ctx, r.ID); err != nil {
			return err
		}
	}
	return x.c.finishCharge(ctx, r, p, paid)
}
func (c *coordinator) finishCharge(ctx context.Context, r lease.Reservation, p lease.SettlementParams, paid bool) error {
	if !paid {
		if _, e := c.reader.Settle(ctx, r, p.Outcome, p.ActualAmount, time.Now().UTC()); e != nil {
			return lease.ErrRuntimePending
		}
	}
	got, e := c.reader.LoadReservation(ctx, r.ID)
	if e != nil || got.Outcome != p.Outcome || got.ActualMicros != 7 || got.ID != r.ID || !maps.Equal(got.LeaseIDs, r.LeaseIDs) {
		return lease.ErrReservationConflict
	}
	return nil
}

func billingPlans(t *testing.T, pairs [20]*coordinator, req [20]Request, holds [20][32]byte) invoices {
	pins := map[string]registration{}
	if json.NewDecoder(io.LimitReader(os.Stdin, 16384)).Decode(&pins) != nil || len(pins) != 3 {
		t.Fatal("billing pins")
	}
	b := invoices{}
	for i, q := range req {
		id := fmt.Sprintf("%x", q.Auction)
		pin, ok := pins[id]
		if !ok {
			continue
		}
		raw, err := os.ReadFile(proofPath(id))
		if err != nil {
			t.Fatal(err)
		}
		var event ID
		var ev []byte
		if err = pairs[i].db.QueryRowContext(t.Context(), "SELECT event_id FROM fc_fact WHERE tenant=? AND opportunity=? AND kind='accepted'", q.Tenant[:], q.Opportunity[:]).Scan(&ev); err != nil || copy(event[:], ev) != 16 {
			t.Fatal("event", err)
		}
		f, e := (signedAuthority{q, pin.Scope, pin.Key, raw}).verified(t.Context(), holds[i], event)
		if e != nil || f.Kind != accepted {
			t.Fatal("not accepted", e)
		}
		b[id] = invoice{pairs[i], q, f, fmt.Sprintf("%x", pin.Scope.Source), nil}
	}
	if len(b) != 3 {
		t.Fatal("wrong winners")
	}
	return b
}

type lostCharge struct {
	http.ResponseWriter
	drop *atomic.Bool
}

func (w lostCharge) WriteHeader(status int) {
	if status == 204 && w.drop.CompareAndSwap(true, false) {
		panic(http.ErrAbortHandler)
	}
	w.ResponseWriter.WriteHeader(status)
}

type recordingStore struct {
	invoices
	faults atomic.Int32
	first  atomic.Pointer[lease.SettlementParams]
}

func (s *recordingStore) SettleReservation(ctx context.Context, p lease.SettlementParams) error {
	s.first.CompareAndSwap(nil, &p)
	err := s.invoices.SettleReservation(ctx, p)
	if err != nil && strings.Contains(err.Error(), "test rollback") {
		s.faults.Add(1)
	}
	return err
}

func chargeServer(t *testing.T, b *recordingStore, key []byte, codec *lease.TokenCodec, drop *atomic.Bool) *httptest.Server {
	s := adapter.NewServer(&config.Config{ServiceName: "dsp"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	s.SetTokenCodec(codec)
	s.SetSettlementStore(b)
	h := s.Handler()
	mux := http.NewServeMux()
	var seen sync.Map
	mux.HandleFunc("POST /rtb/v1/billable/{bid_id}", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 65536))
		nonce, e := requestauth.Verify(r, body, key, time.Now(), time.Minute)
		var m struct {
			Bid string `json:"bid_id"`
			Ref string `json:"reservation_ref"`
		}
		if err != nil || e != nil || r.Host != "127.0.0.1:8081" || r.URL.RawQuery != "" || json.Unmarshal(body, &m) != nil || m.Bid != r.PathValue("bid_id") {
			w.WriteHeader(403)
			return
		}
		claims, e := codec.Open(m.Ref, time.Now())
		x, ok := b.invoices[claims.AuctionID]
		if e != nil || !ok || !x.accepts(claims, m.Bid) {
			w.WriteHeader(403)
			return
		}
		if _, dup := seen.LoadOrStore(nonce, true); dup {
			w.WriteHeader(403)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		// Drop only after all production middleware has returned.
		reply := httptest.NewRecorder()
		h.ServeHTTP(reply, r)
		lostCharge{w, drop}.WriteHeader(reply.Code)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func billWinners(t *testing.T, pairs [20]*coordinator, req [20]Request, holds [20][32]byte) {
	codec := billingCodec(t)
	b := &recordingStore{invoices: billingPlans(t, pairs, req, holds)}
	secret := []byte(rand.Text() + rand.Text())
	var drop atomic.Bool
	drop.Store(true)
	srv := chargeServer(t, b, secret, codec, &drop)
	tr := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != "127.0.0.1:8081" || network != "tcp" {
			return nil, ErrPlan
		}
		return (&net.Dialer{}).DialContext(ctx, network, srv.Listener.Addr().String())
	}}
	client := &http.Client{Transport: tr}
	db := supplyDB(t)
	if _, err := synthetic.DrainFrequency(t.Context(), db, "bad", client, secret, time.Now()); err == nil {
		t.Fatal("invalid tenant")
	}
	rollbackCharge(t, b, func() (int, error) {
		return synthetic.DrainFrequency(t.Context(), db, fmt.Sprintf("%x", req[0].Tenant), client, secret, time.Now())
	})
	counts := []int{2, 1, 0}
	if os.Getenv("PAIR_DROP") == "reservation" {
		armLoss(t, b)
		counts[0] = 1
	}
	for i, want := range counts {
		n, err := synthetic.DrainFrequency(t.Context(), db, fmt.Sprintf("%x", req[0].Tenant), client, secret, time.Now().Add(time.Duration(i+1)*5*time.Second))
		if err != nil || n != want || drop.Load() {
			t.Fatal("delivery", n, err, drop.Load())
		}
		if i == 0 {
			var uncertain int
			if err = db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM ssp_billable_outbox WHERE tenant_id=? AND status='pending' AND attempt_count=2 AND last_http_status=0", req[0].Tenant[:]).Scan(&uncertain); err != nil || uncertain != 1 {
				t.Fatal("missing lost ack", uncertain, err)
			}
			replayCharge(t, b)
		}
		var count, total int
		err = pairs[0].db.QueryRowContext(t.Context(), "SELECT COUNT(*),COALESCE(SUM(amount_micros),0) FROM advertiser_spend_ledger WHERE tenant_id=?", req[0].Tenant[:]).Scan(&count, &total)
		if err != nil || count != 3 || total != 21 {
			t.Fatal("spend", count, total, err)
		}
	}
	checkpointTwenty(t, pairs, req, holds, b.invoices)
}

func (x invoice) matches(p lease.SettlementParams) bool {
	return p.TenantID == fmt.Sprintf("%x", x.q.Tenant) && p.ImpID == fmt.Sprintf("%x", x.q.Imp) && p.BidID == fmt.Sprintf("%x", x.q.Bid.Bid) && p.SourceEventKey == x.source && p.EventID == fmt.Sprintf("%x", x.f.Proof) && p.Currency == "USD" && p.ActualAmount == 7 && p.Outcome == lease.OutcomeBillable
}

func (x invoice) accepts(c lease.ReservationClaims, bid string) bool {
	return c.ReservationID != "" && c.BidID == bid && c.LineItemID == fmt.Sprintf("%x", x.c.dedicatedLine) && c.ImpressionID == fmt.Sprintf("%x", x.q.Imp) && c.Currency == "USD" && c.ReservedMicros == 7
}

func rollbackCharge(t *testing.T, b *recordingStore, drain func() (int, error)) {
	ctx := t.Context()
	for _, x := range b.invoices {
		db := x.c.db
		if _, err := db.ExecContext(ctx, "CREATE TRIGGER reject_spend BEFORE INSERT ON advertiser_spend_ledger FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test rollback'"); err != nil {
			t.Fatal(err)
		}
		n, err := drain()
		if _, e := db.ExecContext(ctx, "DROP TRIGGER reject_spend"); e != nil {
			t.Fatal(e)
		}
		if n != 0 || err != nil || b.first.Load() == nil || b.faults.Load() != 3 {
			t.Fatal("rollback", n, err, b.faults.Load())
		}
		var count int
		if e := db.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM fc_charge_gate)+(SELECT COUNT(*) FROM budget_reservation_settlement)+(SELECT COUNT(*) FROM dsp_delivery_event)").Scan(&count); e != nil || count != 0 {
			t.Fatal("partial", count, e)
		}
		break
	}
	for _, x := range b.invoices {
		checkLeases(t, x.c, x.q, 93)
	}
	checkChargeRejections(t, b)
}
func checkChargeRejections(t *testing.T, b *recordingStore) {
	ctx := t.Context()
	p := *b.first.Load()
	for _, edit := range []func(*lease.SettlementParams){
		func(m *lease.SettlementParams) { m.TenantID = "other" },
		func(m *lease.SettlementParams) { m.ActualAmount-- },
		func(m *lease.SettlementParams) { m.EventID = "other" },
		func(m *lease.SettlementParams) { m.SourceEventKey = "other" },
		func(m *lease.SettlementParams) { m.LeaseIDs = nil },
	} {
		bad := p
		edit(&bad)
		if b.SettleReservation(ctx, bad) == nil {
			t.Fatal("invalid charge")
		}
	}
	x := b.invoices[p.AuctionID]
	store, e := lease.NewSQLBudgetStore(x.c.db, p.TenantID)
	if e != nil {
		t.Fatal(e)
	}
	p.OccurredAt = x.f.At
	if store.ChargeSynthetic(ctx, p, lease.ChargeFence{Fact: x.f.digest(), Hold: x.f.Hold}) == nil || store.SettleReservation(ctx, p) == nil {
		t.Fatal("missing receipt or bypass")
	}
	rejectUnconfirmed(t, x, p, store)
	p.ActualAmount--
	if store.ChargeSynthetic(ctx, p, lease.ChargeFence{}) == nil {
		t.Fatal("wrong risk")
	}
}
func replayCharge(t *testing.T, b *recordingStore) {
	ctx := t.Context()
	p := *b.first.Load()
	if x := b.invoices[p.AuctionID]; x.fault != nil {
		checkMissing(t, x, p)
	}
	result := make(chan error, 4)
	for range 4 {
		go func() { result <- b.SettleReservation(ctx, p) }()
	}
	for range 4 {
		if err := <-result; !expectedReplay(b.invoices[p.AuctionID], err) {
			t.Fatal("concurrent receipt", err)
		}
	}
	for _, x := range b.invoices {
		id, err := preparedID(ctx, x.c.db, x.q, 7)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range x.c.demands(x.q, 7) {
			n, e := x.c.reader.ScopeAvailable(ctx, d.ScopeID, lease.SyntheticLeaseID(id, d.ScopeID))
			if n != 93 || e != nil {
				t.Fatal("grant reuse", n, e)
			}
		}
	}
}

func rejectUnconfirmed(t *testing.T, x invoice, p lease.SettlementParams, s *lease.SQLBudgetStore) {
	ctx := t.Context()
	r, e := x.c.reader.LoadReservation(ctx, p.ReservationID)
	if e != nil {
		t.Fatal(e)
	}
	receipt := receiptHash(attemptKey{reservation: r.ID, hold: x.f.Hold}, r, p.Demands)
	f := lease.ChargeFence{Hold: x.f.Hold, Fact: x.f.digest(), Receipt: receipt, Lookup: true}
	if !errors.Is(s.ChargeSynthetic(ctx, p, f), lease.ErrReservationConflict) {
		t.Fatal("lookup allowed missing receipt")
	}
	f.Lookup = false
	gateFailure(t, x, p, f, s)
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if s.ChargeSynthetic(cancelled, p, f) == nil {
		t.Fatal("cancelled")
	}
	p.LeaseIDs = maps.Clone(p.LeaseIDs)
	p.LeaseIDs[p.Demands[0].ScopeID] = p.LeaseIDs[p.Demands[1].ScopeID]
	if !errors.Is(s.ChargeSynthetic(ctx, p, f), lease.ErrInvalidSettlement) {
		t.Fatal("swapped lease")
	}
}

// Failure to create OR remove the session guard must roll back both scopes.
func gateFailure(t *testing.T, x invoice, p lease.SettlementParams, f lease.ChargeFence, s *lease.SQLBudgetStore) {
	ctx := t.Context()
	db := x.c.db
	for _, op := range []string{"INSERT", "DELETE"} {
		if _, e := db.ExecContext(ctx, "CREATE TRIGGER reject_gate BEFORE "+op+" ON fc_charge_gate FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='gate failure'"); e != nil {
			t.Fatal(e)
		}
		err := s.ChargeSynthetic(ctx, p, f)
		if _, e := db.ExecContext(ctx, "DROP TRIGGER reject_gate"); e != nil {
			t.Fatal(e)
		}
		if err == nil || !strings.Contains(err.Error(), "gate failure") {
			t.Fatal("gate", op, err)
		}
		checkLeases(t, x.c, x.q, 93)
	}
}
