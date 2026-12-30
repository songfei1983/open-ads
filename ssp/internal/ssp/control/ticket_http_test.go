//go:build qualitylive && inventorylive

package control

import (
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
)

const decisionBody = `{"action":"decide","result":"block","version":1,"evidence":"01010101010101010101010101010101"}`
const appealBody = `{"action":"appeal","result":"review","version":2,"evidence":"02020202020202020202020202020202"}`
const closeBody = `{"action":"close","result":"allow","version":3,"evidence":"03030303030303030303030303030303"}`

type ticketClient struct {
	*httptest.Server
	path string
}

func serveTickets(t *testing.T, p *reviewProbe) *ticketClient {
	t.Helper()
	s := httptest.NewTLSServer(quality.TicketHandler(p.access))
	t.Cleanup(s.Close)
	return &ticketClient{s, "/admin/v2/quality/tickets/" + hex.EncodeToString(p.id[:])}
}

func (c *ticketClient) post(t *testing.T, token, route, key, body string, status int, version int) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), "POST", c.URL+c.path+route, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("X-Actor", "fake")
	req.Header.Set("X-Tenant-ID", "fake")
	req.Header.Set("Idempotency-Key", key)
	res, err := c.Client().Do(req)
	if status == 0 && err != nil {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(res.Body)
	if res.Body.Close() != nil || err != nil {
		t.Fatal("read")
	}
	if status == 503 && res.Header.Get("Ticket-Recovery") != "lookup-only" {
		t.Fatal("unknown commit must require receipt lookup")
	}
	want := ""
	if version > 0 {
		want = fmt.Sprintf(`{"version":%d}`, version)
	}
	if res.StatusCode != status || res.Header.Get("Cache-Control") != "no-store" || string(data) != want {
		t.Fatalf("%s want %d version %d got %d bytes=%d", route, status, version, res.StatusCode, len(data))
	}
}

func TestTicketHTTP(t *testing.T) {
	p := seedReview(t, 70)
	before := p.bookTicket(t)
	c := serveTickets(t, p)
	c.post(t, parentID, "/receipt", parentID, decisionBody, 404, 0)
	c.post(t, policyID, "/actions", parentID, decisionBody, 404, 0)
	c.post(t, "expired-synthetic-credential-000001", "/actions", parentID, decisionBody, 401, 0)
	for _, field := range []string{"actor", "tenant", "publisher", "owner", "role", "action"} {
		c.post(t, parentID, "/actions", parentID, `{"`+field+`":"fake",`+decisionBody[1:], 400, 0)
	}
	c.post(t, parentID, "/actions", "bad", decisionBody, 400, 0)
	c.post(t, parentID, "/actions", parentID, decisionBody, 200, 2)
	c.post(t, parentID, "/actions", parentID, decisionBody, 200, 2)
	c.post(t, parentID, "/actions", parentID, strings.Replace(decisionBody, "block", "allow", 1), 404, 0)
	c.post(t, parentID, "/actions", policyID, appealBody, 404, 0)
	c.post(t, policyID, "/actions", policyID, appealBody, 200, 3)
	c.post(t, parentID, "/actions", resourceID, closeBody, 404, 0)
	c.post(t, resourceID, "/actions", resourceID, closeBody, 200, 4)
	c.post(t, parentID, "/receipt", parentID, decisionBody, 200, 2)
	inventorySQL(t, p.iam, "UPDATE synthetic_ticket_grant SET revoked_at=UTC_TIMESTAMP(6) WHERE tenant_id=?", p.a[:])
	c.post(t, parentID, "/receipt", parentID, decisionBody, 404, 0)
	c.post(t, resourceID, "/actions", resourceID, closeBody, 404, 0)
	p.checkRows(t, 3)
	if after := p.money(t); before != after {
		t.Fatal("ledger changed")
	}
}

func (p *reviewProbe) bookTicket(t *testing.T) string {
	t.Helper()
	store, err := ledger.NewStore(p.supply, hex.EncodeToString(p.a[:]))
	if err != nil {
		t.Fatal(err)
	}
	var site string
	if err = p.supply.QueryRowContext(t.Context(), "SELECT HEX(property_id) FROM synthetic_ticket WHERE tenant_id=? AND ticket_id=?", p.a[:], p.id[:]).Scan(&site); err != nil {
		t.Fatal(err)
	}
	imp := ledger.Impression{AuctionID: "ticket", BidID: "bid", ImpID: "1", PublisherID: parentID, PropertyID: site, PlacementID: resourceID, DSPID: policyID, CreativeID: resourceID, Currency: "USD", AmountMicros: 2500, OccurredAt: time.Now().UTC(), ReservationRef: "synthetic", BURLTarget: "https://bid.test/bill", PolicyVersion: 3}
	if r, err := store.RecordImpression(t.Context(), imp); err != nil || r.Status != "accepted" {
		t.Fatal("booking", err)
	}
	return p.money(t)
}

func (p *reviewProbe) money(t *testing.T) string {
	t.Helper()
	var snapshot string
	err := p.supply.QueryRowContext(t.Context(), `SELECT CONCAT(HEX(l.entry_id),HEX(e.event_id),l.recorded_at)
 FROM publisher_payable_ledger l JOIN ssp_delivery_event e ON e.tenant_id=l.tenant_id AND e.event_id=l.source_event_id
 JOIN ssp_billable_outbox o ON o.tenant_id=e.tenant_id AND o.event_id=e.event_id
 WHERE l.tenant_id=? AND l.amount_micros=2500 AND o.amount_micros=2500 AND o.status='pending'
 AND l.currency='USD' AND l.entry_type='billable'`, p.a[:]).Scan(&snapshot)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"publisher_payable_ledger", "ssp_delivery_event", "ssp_billable_outbox"} {
		var n int
		if err := p.supply.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM "+table+" WHERE tenant_id=?", p.a[:]).Scan(&n); err != nil || n != 1 {
			t.Fatal(table, n, err)
		}
	}
	return snapshot
}

type abortReply struct {
	http.ResponseWriter
	dropped *atomic.Int32
}

func (w abortReply) Write(_ []byte) (int, error) {
	w.dropped.Add(1)
	panic(http.ErrAbortHandler)
}

func TestTicketHTTPRecovery(t *testing.T) {
	p := seedReview(t, 71)
	other := seedReview(t, 72)
	before := p.bookTicket(t)
	c := serveTickets(t, p)
	c.post(t, "", "/actions", parentID, decisionBody, 401, 0)
	c.post(t, parentID, "/actions?tenant=fake", parentID, decisionBody, 400, 0)
	c.post(t, parentID, "/actions", strings.Repeat("z", 32), decisionBody, 400, 0)
	c.post(t, parentID, "/actions", parentID, "[]", 400, 0)
	c.post(t, parentID, "/actions", parentID, `{"action":"decide"`, 400, 0)
	wrong := *c
	wrong.path = "/admin/v2/quality/tickets/" + resourceID
	wrong.post(t, parentID, "/actions", parentID, decisionBody, 404, 0)
	p.checkRows(t, 0)
	var dropped atomic.Int32
	handler := quality.TicketHandler(p.access)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(abortReply{w, &dropped}, r)
	}))
	defer server.Close()
	loss := ticketClient{server, c.path}
	loss.post(t, parentID, "/actions", parentID, decisionBody, 0, 0)
	if dropped.Load() != 1 {
		t.Fatal("expected one aborted reply")
	}
	p.checkRows(t, 1)
	foreign := serveTickets(t, other)
	foreign.post(t, parentID, "/receipt", parentID, decisionBody, 404, 0)
	other.checkRows(t, 0)
	c.post(t, parentID, "/receipt", parentID, decisionBody, 200, 2)
	c.post(t, parentID, "/actions", parentID, decisionBody, 200, 2)
	p.checkRows(t, 1)
	if p.money(t) != before {
		t.Fatal("lost response changed ledger")
	}
}
