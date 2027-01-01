//go:build frequencylive && consentlive && frequencybridge && budgetpair

package frequency

import (
	"errors"
	"fmt"
	"testing"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
)

func checkpointTwenty(t *testing.T, pairs [20]*coordinator, req [20]Request, holds [20][32]byte, b invoices) {
	ctx := t.Context()
	permits := verifiedPermits(t, pairs[0].db, req, holds, true)
	for i, q := range req {
		c, v := pairs[i], permits[i]
		r, f := terminalInputs(t, c, q, v, holds[i])
		x, issued := b[fmt.Sprintf("%x", q.Auction)]
		if issued {
			f.Seal = x.f.digest()
		}
		store, e := lease.NewSQLBudgetStore(c.db, fmt.Sprintf("%x", q.Tenant))
		if e != nil {
			t.Fatal(e)
		}
		rejectTerminal(t, c, store, r, f, issued)
		err := store.PinTerminal(ctx, c.reader, r, f, issued)
		if x.fault != nil {
			if err == nil {
				t.Fatal("missing reservation admitted")
			}
			continue
		}
		if err != nil {
			t.Fatal("terminal", i, issued, err)
		}
		if store.PinTerminal(ctx, c.reader, r, f, issued) == nil {
			t.Fatal("second write")
		}
		checkTerminal(t, q, r, f)
	}
}
func checkTerminal(t *testing.T, q Request, r lease.Reservation, f lease.ReturnFence) {
	db := bridgeDB(t)
	var one int
	if e := db.QueryRowContext(t.Context(), "SELECT 1 FROM fc_terminal_evidence WHERE tenant=? AND reservation=? AND generation=? AND hold_digest=? AND receipt=? AND terminal=?", q.Tenant[:], r.ID, f.Generation, f.Hold[:], f.Receipt[:], f.Seal[:]).Scan(&one); e != nil {
		t.Fatal(e)
	}
}

func rejectTerminal(t *testing.T, c *coordinator, s *lease.SQLBudgetStore, r lease.Reservation, f lease.ReturnFence, issued bool) {
	for _, edit := range []func(*lease.ReturnFence){
		func(v *lease.ReturnFence) { v.Generation++ },
		func(v *lease.ReturnFence) { v.Seal[0] ^= 1 },
		func(v *lease.ReturnFence) { v.Receipt[0] ^= 1 },
		func(v *lease.ReturnFence) { v.Ticket[0] ^= 1 },
	} {
		bad := f
		edit(&bad)
		if !errors.Is(s.PinTerminal(t.Context(), c.reader, r, bad, issued), lease.ErrInvalidLease) {
			t.Fatal("unbound terminal")
		}
	}
	if s.PinTerminal(t.Context(), c.reader, r, f, !issued) == nil {
		t.Fatal("wrong terminal type")
	}
}

func terminalInputs(t *testing.T, c *coordinator, q Request, v permit, hold [32]byte) (lease.Reservation, lease.ReturnFence) {
	id, e := preparedID(t.Context(), c.db, q, 7)
	if e != nil {
		t.Fatal(e)
	}
	r := lease.Reservation{ID: id, Demands: c.demands(q, 7), LeaseIDs: map[string]string{}}
	for _, d := range r.Demands {
		r.LeaseIDs[d.ScopeID] = lease.SyntheticLeaseID(id, d.ScopeID)
	}
	k := attemptKey{q.Generation, q.PolicyVersion, q.Bid, id, hold}
	receipt := receiptHash(k, r, r.Demands)
	f := lease.ReturnFence{Subject: q.Subject, Config: configHash(q), Generation: q.Generation, Policy: q.PolicyVersion, Opportunity: q.Opportunity, Auction: q.Auction, Imp: q.Imp, Bid: q.Bid.Bid, Hold: k.hold, Ticket: v.ticket, Digest: v.digest(q.Subject), Receipt: receipt, Seal: sealID(k, receipt, v.ticket)}
	return r, f
}
