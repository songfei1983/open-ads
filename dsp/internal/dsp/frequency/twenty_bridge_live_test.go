//go:build frequencylive && consentlive && frequencybridge

package frequency

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Pin a synthetic seat projection independently of every disclosure. Only
// precomputed plan receipts travel back to the grant assembly.
func TestFrequencyTwentyBridge(t *testing.T) {
	at, e := strconv.ParseInt(os.Getenv("PLAN_SECOND"), 10, 64)
	if e != nil {
		t.Fatal(e)
	}
	r := request()
	r.Tenant = ID{4}
	if _, e = hex.Decode(r.Subject[:], []byte("259b24a91b2684b9da7792a762cf1f84a58380e0fb1e02c10f86d49c5c8331fe")); e != nil {
		t.Fatal(e)
	}
	r.Earliest = time.Unix(at, 0).UTC()
	r.Deadline = r.Earliest.Add(time.Minute)
	var holds [20][32]byte
	var req [20]Request
	for i := range req {
		q := opportunity(r, byte(i+1))
		q.Auction[0] = byte(i + 1)
		req[i] = q
		p, err := Build(q)
		if err != nil {
			t.Fatal(err)
		}
		holds[i] = receiptID(q, p)
	}
	mode := os.Getenv("PLAN_ACTION")
	switch mode {
	case "plan":
	case "reserve", "closed":
		verifyTwenty(t, req, holds, mode == "closed")
	default:
		t.Fatal("bad mode")
	}
	if e = json.NewEncoder(os.Stdout).Encode(holds); e != nil {
		t.Fatal(e)
	}
}

func verifyTwenty(t *testing.T, req [20]Request, holds [20][32]byte, closed bool) {
	ctx := t.Context()
	db := bridgeDB(t)
	tickets := strings.Split(os.Getenv("PLAN_TICKET"), ",")
	if len(tickets) != 20 {
		t.Fatal("incomplete pins")
	}
	var permits [20]permit
	for i, q := range req {
		v := readBridgePermit(t, db, q, holds[i], tickets[i])
		digest := v.digest(q.Subject)
		var ok bool
		e := db.QueryRowContext(ctx, `SELECT digest=? AND closed=? AND (closed OR (consumed=0 AND until_us>UNIX_TIMESTAMP(UTC_TIMESTAMP(6))*1000000))
 FROM frequency_inbox WHERE tenant=? AND ticket=?`, digest[:], closed, fmt.Sprintf("%x", q.Tenant), tickets[i]).Scan(&ok)
		if e != nil || !ok {
			t.Fatal("unverified inbox", i, e)
		}
		permits[i] = v
	}
	if !closed {
		bridgeGuard(t, db, req[0])
		countRows(t, db, req[0], 0, 0)
		if id, e := permits[0].reserve(ctx, db, req[1], time.Now().UTC()); !errors.Is(e, sql.ErrNoRows) || id != ([32]byte{}) {
			t.Fatal("swapped hold", e)
		}
		countRows(t, db, req[0], 0, 0)
		competeTwenty(t, [2]*sql.DB{db, bridgeDB(t)}, req, permits, holds)
	}
	used := 0
	for i, q := range req {
		var n int
		if e := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM fc_hold WHERE tenant=? AND opportunity=?", q.Tenant[:], q.Opportunity[:]).Scan(&n); e != nil {
			t.Fatal(e)
		}
		if n == 1 {
			if phase, e := inspect(ctx, db, q); e != nil || phase != "held" {
				t.Fatal("hold mismatch", i, e)
			}
			used++
		}
		permitRow(t, db, q, permits[i], n == 1, closed)
	}
	if used != 3 {
		t.Fatal("wrong occupancy", used)
	}
	p, e := Build(req[0])
	if e != nil {
		t.Fatal(e)
	}
	countRows(t, db, req[0], 3, 3*len(p.holds))
}

func competeTwenty(t *testing.T, db [2]*sql.DB, req [20]Request, v [20]permit, holds [20][32]byte) {
	ctx := t.Context()
	start := make(chan struct{})
	type result struct {
		i   int
		id  [32]byte
		err error
	}
	results := make(chan result, 20)
	for i, q := range req {
		go func() {
			<-start
			id, e := v[i].reserve(ctx, db[i%2], q, time.Now().UTC())
			results <- result{i, id, e}
		}()
	}
	close(start)
	var won, denied int
	for range req {
		r := <-results
		// A rollback failure joined to capacity is not a definitive refusal.
		_, joined := r.err.(interface{ Unwrap() []error })
		switch {
		case r.err == nil && r.id == holds[r.i]:
			won++
		case errors.Is(r.err, errCapacity) && !joined && r.id == ([32]byte{}):
			denied++
		default:
			t.Error("unexpected reservation", r.i, r.err)
		}
	}
	if won != 3 || denied != 17 {
		t.Fatal(won, denied)
	}
}
