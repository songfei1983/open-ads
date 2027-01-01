//go:build frequencylive && budgetpair && rolloutpair

package frequency

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"testing"
)

// Independent frequency worker. The only shared inputs are trusted tenant
// and line IDs. No actual user reference is passed through preview.
func TestRolloutFrequencyWorker(t *testing.T) {
	r := rolloutRequest(t)
	db := liveDB(t)
	ctx := t.Context()
	mode := os.Getenv("FC_MODE")
	if mode == "fill" {
		raw, e := json.Marshal(r.Limits)
		if e != nil {
			t.Fatal(e)
		}
		cfg := configHash(r)
		execLive(t, db, "INSERT INTO fc_guard(tenant,subject_ref,gen,policy_ver,config_hash,limits_json) VALUES(?,?,?,?,?,?)", r.Tenant[:], r.Subject[:], r.Generation, r.PolicyVersion, cfg[:], raw)
	} else if mode != "paused" && mode != "republished" && mode != "enabled" {
		t.Fatal(mode)
	}
	h, e := rebuildHot(ctx, db, hotClient(t), r, r.Earliest)
	if e != nil {
		t.Fatal(e)
	}
	for i := range 3 {
		q := opportunity(r, byte(i+1))
		if mode == "fill" {
			if _, err := reservePlan(ctx, db, q, q.Earliest, hotPermit{permitFixture(t, db, q), h}); err != nil {
				t.Fatal(err)
			}
		}
		p, err := Build(q)
		if err != nil {
			t.Fatal(err)
		}
		id := receiptID(q, p)
		var n int
		err = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM fc_hold WHERE tenant=? AND opportunity=? AND phase='held' AND receipt=?", q.Tenant[:], q.Opportunity[:], id[:]).Scan(&n)
		if err != nil || n != 1 {
			t.Fatal("missing original hold", err)
		}
	}
	countRows(t, db, r, 3, 9)
	q := opportunity(r, map[string]byte{"fill": 4, "paused": 5, "republished": 6, "enabled": 7}[mode])
	v := permitFixture(t, db, q)
	if _, err := reservePlan(ctx, db, q, q.Earliest, hotPermit{v, h}); !errors.Is(err, errCapacity) {
		t.Fatal("cap bypass", err)
	}
	permitRow(t, db, q, v, false, false)
	countRows(t, db, r, 3, 9)
	t.Log("original receipts=3, allocations=9, capacity denied, ticket unconsumed")
}

func rolloutRequest(t *testing.T) Request {
	r := request()
	for k, dst := range map[string][]byte{"FC_TENANT": r.Tenant[:], "FC_LINE": r.Limits[0].Resource[:]} {
		src, e := hex.DecodeString(os.Getenv(k))
		if e != nil || len(src) != len(dst) {
			t.Fatal(k)
		}
		copy(dst, src)
	}
	return r
}
