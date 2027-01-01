//go:build frequencylive && consentlive && frequencybridge

package frequency

import (
	"database/sql"
	"encoding/json"
	"os"
	"testing"
	"time"

	p "github.com/songfei1983/open-ads/identity/frequencyproof"
)

// Keep the pre-exposure issuer pin and original terminal private to this
// process. The parent supplies a barrier, never a public key or an event.
func history(t *testing.T, db *sql.DB, r Request, v permit, hold [32]byte) {
	t.Helper()
	ctx := t.Context()
	verifyRetained(t, db, r, "held")
	permitRow(t, db, r, v, true, false)
	route := p.Route{Issuer: p.ID{1}, Seat: p.ID{2}, Tenant: r.Tenant, Opportunity: r.Opportunity, Auction: r.Auction, Imp: r.Imp, Bid: r.Bid.Bid, Hold: hold, Generation: r.Generation, Policy: r.PolicyVersion, Latest: r.Earliest.UnixNano(), Upper: r.Deadline.Add(r.Skew).UnixNano()}
	a := pairIssuer(t, r, route, "history")
	f, ok := p.Verify(a.key, a.scope, a.packet)
	if !ok || f.Kind != p.Accepted || f.At > time.Now().UnixNano() {
		t.Fatal("expected historical acceptance")
	}
	if err := json.NewEncoder(os.Stdout).Encode(hold); err != nil {
		t.Fatal(err)
	}
	var closed bool
	if json.NewDecoder(os.Stdin).Decode(&closed) != nil || !closed {
		t.Fatal("missing withdrawal barrier")
	}
	permitRow(t, db, r, v, true, true)
	if _, err := v.reserve(ctx, db, opportunity(r, 42), r.Earliest); err == nil {
		t.Fatal("closed ticket reused")
	}
	verifyRetained(t, db, r, "held")
	s := settler{db, a}
	out, err := s.consume(ctx, r, f.Event)
	if err != nil || out.Phase != "committed" || out.Correction || out.Frozen {
		t.Fatal(out, err)
	}
	again, err := (settler{bridgeDB(t), a}).consume(ctx, r, f.Event)
	if err != nil || again != out {
		t.Fatal("replay", err)
	}
	checkActualWindow(t, db, r, f)
}
func checkActualWindow(t *testing.T, db *sql.DB, r Request, f p.Fact) {
	t.Helper()
	var used, wrong int
	err := db.QueryRowContext(t.Context(), "SELECT SUM(used),SUM(used AND NOT(starts<=? AND ends>?)) FROM fc_allocation WHERE tenant=?", f.At/1e9, f.At/1e9, r.Tenant[:]).Scan(&used, &wrong)
	if err != nil || used != len(r.Limits) || wrong != 0 {
		t.Fatal("wrong actual window", used, wrong, err)
	}
}
