//go:build inventorylive && qualitylive && consentlive

package control

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity"
	"github.com/songfei1983/open-ads/identity/rbac"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/quality"
)

func TestTicketSource(t *testing.T) {
	p := probeInventory(t)
	p.a = rbac.ID{15: 85}
	p.seed(t, p.a, "source")
	f := identity.BrandFrame{Tenant: p.a, Auction: [16]byte{9}, Imp: [16]byte{15: 1}, Advertiser: [16]byte{22}, Content: 1, Classification: 2, Supply: 1, Policy: 3, Outcome: "review", Until: time.Now().UTC().Add(time.Minute)}
	var site string
	if err := p.supply.QueryRowContext(t.Context(), "SELECT HEX(property_id) FROM property WHERE tenant_id=?", p.a[:]).Scan(&site); err != nil {
		t.Fatal(err)
	}
	if _, err := hex.Decode(f.Property[:], []byte(site)); err != nil {
		t.Fatal(err)
	}
	dsp := quality.Ref(policyKey)
	open := quality.BindReviewSource(p.supply, f, dsp, "bid")
	store, err := ledger.NewStore(p.supply, hex.EncodeToString(p.a[:]))
	if err != nil {
		t.Fatal(err)
	}
	imp := ledger.Impression{AuctionID: hex.EncodeToString(f.Auction[:]), BidID: "bid", ImpID: "1", PublisherID: parentID, PropertyID: site, PlacementID: resourceID, DSPID: policyID, CreativeID: resourceID, Currency: "USD", AmountMicros: 2500, OccurredAt: time.Now().UTC(), ReservationRef: "synthetic", BURLTarget: "https://bid.test/bill", PolicyVersion: 3}
	booked, err := store.RecordImpression(t.Context(), imp)
	if err != nil || booked.Status != "accepted" {
		t.Fatal("booking", err)
	}
	var id quality.Ref
	if _, err = hex.Decode(id[:], []byte(booked.EventID)); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*identity.BrandFrame){
		func(x *identity.BrandFrame) { x.Auction[0]++ }, func(x *identity.BrandFrame) { x.Property[0]++ }, func(x *identity.BrandFrame) { x.Tenant[0]++ }, func(x *identity.BrandFrame) { x.Imp[15]++ },
		func(x *identity.BrandFrame) { x.Until = time.Unix(1, 0) }, func(x *identity.BrandFrame) { x.Advertiser = [16]byte{} },
	} {
		other := f
		change(&other)
		if quality.BindReviewSource(p.supply, other, dsp, "bid")(t.Context(), id, other.Digest()) == nil {
			t.Fatal("foreign source")
		}
	}
	foreign := id
	foreign[0] ^= 1
	if open(t.Context(), foreign, f.Digest()) == nil || quality.BindReviewSource(p.supply, f, dsp, "other")(t.Context(), id, f.Digest()) == nil || quality.BindReviewSource(p.supply, f, quality.Ref{5}, "bid")(t.Context(), id, f.Digest()) == nil {
		t.Fatal("wrong event, bid or DSP")
	}
	wrong := f
	wrong.Supply++
	if open(t.Context(), id, wrong.Digest()) == nil {
		t.Fatal("seller release mismatch")
	}
	probe := &reviewProbe{inventoryProbe: p, id: id, access: ticketSessions(t, p, id)}
	before := probe.money(t)
	if err = open(t.Context(), id, f.Digest()); err != nil {
		t.Fatal(err)
	}
	if open(t.Context(), id, f.Digest()) == nil {
		t.Fatal("duplicate")
	}
	probe.checkSourceTLS(t, before)
}

func (p *reviewProbe) checkSourceTLS(t *testing.T, before string) {
	t.Helper()
	source := func() string {
		var ref string
		err := p.supply.QueryRowContext(t.Context(), `SELECT HEX(q.evidence) FROM synthetic_ticket q JOIN ssp_delivery_event e ON q.tenant_id=e.tenant_id AND q.ticket_id=e.event_id AND q.property_id=e.property_id AND q.publisher_id=e.publisher_id WHERE q.tenant_id=? AND q.ticket_id=? AND q.rule_version=1 AND q.policy_version=3`, p.a[:], p.id[:]).Scan(&ref)
		if err != nil || len(ref) != 32 {
			t.Fatal("source", err)
		}
		return ref
	}
	ref := source()
	c := serveTickets(t, p)
	c.post(t, parentID, "/actions", parentID, `{"source_evidence":"fake",`+decisionBody[1:], 400, 0)
	c.post(t, parentID, "/actions", parentID, decisionBody, 200, 2)
	c.post(t, policyID, "/actions", policyID, appealBody, 200, 3)
	c.post(t, resourceID, "/actions", resourceID, closeBody, 200, 4)
	c.post(t, parentID, "/receipt", parentID, decisionBody, 200, 2)
	p.checkRows(t, 3)
	if ref != source() || strings.EqualFold(ref, strings.Repeat("01", 16)) || before != p.money(t) {
		t.Fatal("source changed")
	}
}
