//go:build frequencylive && consentlive && frequencybridge && budgetpair

package frequency

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	proof "github.com/songfei1983/open-ads/identity/frequencyproof"
	"github.com/songfei1983/open-ads/ssp/synthetic"
)

// Abort after the real tracker committed, before any HTTP status is flushed.
type abortAccepted struct {
	http.ResponseWriter
	abort *atomic.Bool
}

func (w abortAccepted) WriteHeader(code int) {
	if code == 202 && w.abort.CompareAndSwap(true, false) {
		panic(http.ErrAbortHandler)
	}
	w.ResponseWriter.WriteHeader(code)
}

type exposure struct {
	abort   *atomic.Bool
	srv     *httptest.Server
	session *synthetic.FrequencySession
	plan    synthetic.FrequencyAuction
	token   []byte
	ref     string
}
type registration struct {
	Key   ed25519.PublicKey
	Scope proof.Scope
}

func (x exposure) send(ctx context.Context, token []byte, event, path string) int {
	body, err := json.Marshal(map[string]string{"event_token": string(token), "event_id": event, "occurred_at": "2020-01-01T00:00:00Z"})
	if err != nil {
		return 0
	}
	req, err := http.NewRequestWithContext(ctx, "POST", x.srv.URL+path, bytes.NewReader(body))
	if err != nil {
		return 0
	}
	resp, err := x.srv.Client().Do(req)
	if errors.Is(err, io.EOF) {
		return -1
	}
	if err != nil {
		return 0
	}
	if resp.Body.Close() != nil {
		return 0
	}
	return resp.StatusCode
}

func exposeWinners(t *testing.T, db *sql.DB, o *observations) {
	var wins []exposure
	o.winners.Range(func(_, v any) bool { wins = append(wins, v.(exposure)); return true })
	if len(wins) != 3 {
		t.Fatal("winners", len(wins))
	}
	wins[0].rollback(t, db)
	for i, x := range wins {
		x.accept(t, db, o, wins[(i+1)%3].token, i == 0)
	}
	for _, x := range wins {
		p := x.plan
		deadline := o.pins[p.Auction].Scope.Deadline
		time.Sleep(time.Until(time.Unix(0, deadline)))
		if x.send(t.Context(), x.token, p.Tenant+"|"+p.Auction+"|"+p.Bid+"|"+p.Imp, path) != 400 {
			t.Fatal("expired token")
		}
	}
}

const path = "/sdk/v1/impressions"

func (x exposure) accept(t *testing.T, db *sql.DB, o *observations, other []byte, drop bool) {
	ctx := t.Context()
	p := x.plan
	event := p.Tenant + "|" + p.Auction + "|" + p.Bid + "|" + p.Imp
	key, scope := x.pin(t)
	x.first(t, other, event, drop)
	packet, err := x.session.Terminal(ctx)
	if err != nil {
		t.Fatal(err)
	}
	fact, ok := proof.Verify(key, scope, packet)
	if !ok || fact.Kind != proof.Accepted || fact.At < p.Earliest.UnixNano() || fact.At >= scope.Deadline {
		t.Fatal("invalid proof")
	}
	if x.send(ctx, x.token, event, path) != 200 {
		t.Fatal("replay")
	}
	again, err := x.session.Terminal(ctx)
	if err != nil || !bytes.Equal(again, packet) {
		t.Fatal("unstable lookup")
	}
	x.checkLedger(t, db, fact)
	o.pins[p.Auction] = registration{key, scope}
	if err = os.WriteFile(proofPath(p.Auction), packet, 0600); err != nil {
		t.Fatal(err)
	}
}

func (x exposure) pin(t *testing.T) (ed25519.PublicKey, proof.Scope) {
	p := x.plan

	key, scope, e := x.session.Registration()
	if e != nil || scope.Binding != sha256.Sum256(x.token) || scope.Hold != p.Hold || scope.Source != p.SourceKey() || scope.Seat != (proof.ID{2}) || scope.Issuer != (proof.ID{1}) {
		t.Fatal("untrusted registration", e)
	}
	return key, scope
}

func proofPath(auction string) string {
	dir := os.Getenv("PROOF_DIR")
	if !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Join(dir, auction+".proof")
}

// Fault only the isolated batch. No event, payable, outbox or acceptance may
// escape a failed final fact insert. Check the terminal before another POST.
func (x exposure) rollback(t *testing.T, db *sql.DB) {
	ctx := t.Context()
	p := x.plan
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER reject_batch AFTER INSERT ON fc_acceptance FOR EACH ROW
BEGIN IF NEW.tenant_id=UNHEX('04000000000000000000000000000000') THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='acceptance fault'; END IF; END`); err != nil {
		t.Fatal(err)
	}
	status := x.send(ctx, x.token, p.Tenant+"|"+p.Auction+"|"+p.Bid+"|"+p.Imp, path)
	if _, err := db.ExecContext(ctx, "DROP TRIGGER reject_batch"); err != nil {
		t.Fatal(err)
	}
	if _, err := x.session.Terminal(ctx); status != 503 || err == nil {
		t.Fatal("failed fact was not isolated", status)
	}
	var n int
	err := db.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM fc_acceptance WHERE tenant_id=UNHEX(?))+
 (SELECT COUNT(*) FROM ssp_delivery_event WHERE tenant_id=UNHEX(?))+
 (SELECT COUNT(*) FROM publisher_payable_ledger WHERE tenant_id=UNHEX(?))+
 (SELECT COUNT(*) FROM ssp_billable_outbox WHERE tenant_id=UNHEX(?))`, p.Tenant, p.Tenant, p.Tenant, p.Tenant).Scan(&n)
	if err != nil || n != 0 {
		t.Fatal("partial acceptance", n, err)
	}
}

func (x exposure) checkLedger(t *testing.T, db *sql.DB, f proof.Fact) {
	var n int
	err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM fc_acceptance a
JOIN ssp_delivery_event e USING(tenant_id,event_id,auction_id,imp_id,bid_id)
JOIN publisher_payable_ledger l ON l.tenant_id=e.tenant_id AND l.source_event_id=e.event_id AND l.publisher_id=e.publisher_id
JOIN ssp_billable_outbox b ON b.tenant_id=e.tenant_id AND b.event_id=e.event_id AND b.source_event_key=e.source_event_key
WHERE a.tenant_id=? AND a.event_id=? AND a.hold_ref=? AND a.opportunity=? AND a.binding=? AND a.accepted_ns=?
AND e.source_event_key=? AND e.dsp_id=? AND b.reservation_ref=? AND b.status='pending' AND b.attempt_count=0
AND e.occurred_at='2020-01-01 00:00:00' AND e.amount_micros=7 AND b.amount_micros=7 AND l.amount_micros=7 AND l.entry_type='billable'`, f.Tenant[:], f.Event[:], f.Hold[:], f.Opportunity[:], f.Binding[:], f.At, f.Source[:], f.Seat[:], x.ref).Scan(&n)
	if err != nil || n != 1 {
		t.Fatal("ledger", n, err)
	}
}

func consumeHistory(t *testing.T, db *sql.DB, req [20]Request) {
	pins := map[string]registration{}
	if json.NewDecoder(io.LimitReader(os.Stdin, 16384)).Decode(&pins) != nil || len(pins) != 3 {
		t.Fatal("missing trusted pins")
	}
	for _, q := range req {
		id := fmt.Sprintf("%x", q.Auction)
		pin, ok := pins[id]
		if !ok {
			continue
		}
		delete(pins, id)
		consumePin(t, db, q, id, pin)
	}
	if len(pins) != 0 {
		t.Fatal("foreign pins")
	}
}

func consumePin(t *testing.T, db *sql.DB, q Request, id string, pin registration) {
	packet, err := os.ReadFile(proofPath(id))
	if err != nil {
		t.Fatal(err)
	}
	fact, ok := proof.Verify(pin.Key, pin.Scope, packet)
	if !ok || fact.Kind != proof.Accepted || fact.Issuer != (proof.ID{1}) || fact.Seat != (proof.ID{2}) {
		t.Fatal("invalid historical proof")
	}
	a := signedAuthority{q, pin.Scope, pin.Key, packet}
	s := settler{db, a}
	rejectInvalid(t, s, a, q, fact.Event)
	out, e := s.consume(t.Context(), q, fact.Event)
	if e != nil || out != (outcome{Phase: "committed"}) {
		t.Fatal("history", e, out)
	}
	if replay, e := (settler{bridgeDB(t), a}).consume(t.Context(), q, fact.Event); e != nil || replay != out {
		t.Fatal("duplicate", e)
	}
	var used, wrong int
	e = db.QueryRowContext(t.Context(), "SELECT SUM(used),SUM(used AND NOT(starts<=? AND ?<ends)) FROM fc_allocation WHERE tenant=? AND opportunity=?", fact.At/1e9, fact.At/1e9, q.Tenant[:], q.Opportunity[:]).Scan(&used, &wrong)
	if e != nil || used != 2 || wrong != 0 {
		t.Fatal("actual allocation", used, wrong, e)
	}
}

func (x exposure) first(t *testing.T, other []byte, event string, drop bool) {
	ctx := t.Context()
	if drop {
		x.abort.Store(true)
	}
	if _, err := x.session.Terminal(ctx); err == nil {
		t.Fatal("unconfirmed terminal")
	}
	if x.send(ctx, other, event, path) != 400 || x.send(ctx, x.token, "wrong", path) != 400 || x.send(ctx, x.token, event, "/internal/v1/supply/impressions") != 404 {
		t.Fatal("wrong scope or bypass")
	}
	want := 202
	if drop {
		want = -1
	}
	if status := x.send(ctx, x.token, event, path); status != want || x.abort.Load() {
		t.Fatal("first acceptance", status)
	}
}
