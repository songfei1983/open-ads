//go:build frequencylive

package frequency

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestReadOnlyRecovery(t *testing.T) {
	if tenant := os.Getenv("RECOVERY_TENANT"); tenant != "" {
		observeRecovery(t, tenant)
		return
	}
	db := liveDB(t)
	ctx := t.Context()
	r := seed(t, db, 5)
	p, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = lockGuard(ctx, tx, r, configHash(r)); err != nil {
		t.Fatal(err)
	}
	if err = insertPlan(ctx, tx, r, p, receiptID(r, p)); err != nil {
		t.Fatal(err)
	}
	if err = tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	inspectChild(t, r, "unknown")
	countRows(t, db, r, 0, 0)
	// Separate opportunity. Intentionally discard the application result.
	r = opportunity(r, 12)
	if _, err = reserve(ctx, db, r, r.Earliest); err != nil {
		t.Fatal(err)
	}
	inspectChild(t, r, "held")
	inspectChild(t, r, "held")
	later := opportunity(r, 13)
	later.Earliest = r.Deadline.Add(2 * time.Minute)
	later.Deadline = later.Earliest.Add(time.Minute)
	if _, err = reserve(ctx, db, later, later.Earliest); !errors.Is(err, errCapacity) {
		t.Fatal(err)
	}
	inspectChild(t, r, "expired_pending")
	execLive(t, db, "UPDATE fc_guard SET gen=gen+1 WHERE tenant=?", r.Tenant[:])
	inspectChild(t, r, "stale")
	countRows(t, db, r, 1, 6)
}

func inspectChild(t *testing.T, r Request, want string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestReadOnlyRecovery$", "-test.v")
	cmd.Env = []string{"FREQUENCY_DSN=" + os.Getenv("FREQUENCY_READ_DSN"), "RECOVERY_TENANT=" + hex.EncodeToString(r.Tenant[:]), "RECOVERY_EXPECT=" + want, "GORACE=atexit_sleep_ms=0"}
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("observed "+want)) {
		t.Fatalf("child: %v %s", err, out)
	}
	t.Log("observed", want)
}

func observeRecovery(t *testing.T, tenant string) {
	t.Helper()
	r := request()
	r.Skew = time.Second
	if _, err := hex.Decode(r.Tenant[:], []byte(tenant)); err != nil {
		t.Fatal(err)
	}
	db := liveDB(t)
	var user string
	if err := db.QueryRowContext(t.Context(), "SELECT CURRENT_USER()").Scan(&user); err != nil || user != "observer@%" {
		t.Fatal("observer required")
	}
	want := os.Getenv("RECOVERY_EXPECT")
	if want != "unknown" {
		r = opportunity(r, 12)
	}
	got, err := inspect(t.Context(), db, r)
	switch want {
	case "unknown", "stale":
		if !errors.Is(err, sql.ErrNoRows) || got != "" {
			t.Fatal("unproven result", got, err)
		}
	case "held", "expired_pending":
		if err != nil || got != want {
			t.Fatal(got, err)
		}
		for _, edit := range []func(*Request){
			func(x *Request) { x.Tenant[0]++ }, func(x *Request) { x.Subject[0]++ }, func(x *Request) { x.Opportunity[0]++ },
			func(x *Request) { x.Auction[0]++ }, func(x *Request) { x.Imp[0]++ }, func(x *Request) { x.Bid.Bid[0]++ },
			func(x *Request) { x.Generation++ }, func(x *Request) { x.PolicyVersion++ }, func(x *Request) { x.Grace++ },
			func(x *Request) { x.Limits[0].Cap++ },
		} {
			bad := r
			bad.Limits = append([]Limit(nil), r.Limits...)
			edit(&bad)
			if status, e := inspect(t.Context(), db, bad); e == nil || status != "" {
				t.Fatal("mismatch allowed")
			}
		}
	default:
		t.Fatal("unknown case")
	}
	t.Log("observed", want)
}

func TestReadOnlySnapshot(t *testing.T) {
	ctx := t.Context()
	writer := liveDB(t)
	r := seed(t, writer, 6)
	t.Setenv("FREQUENCY_DSN", os.Getenv("FREQUENCY_READ_DSN"))
	reader := liveDB(t)
	p, err := Build(r)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := writer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := tx.Rollback(); e != nil && !errors.Is(e, sql.ErrTxDone) {
			t.Error(e)
		}
	})
	if err = lockGuard(ctx, tx, r, configHash(r)); err != nil {
		t.Fatal(err)
	}
	if err = insertPlan(ctx, tx, r, p, receiptID(r, p)); err != nil {
		t.Fatal(err)
	}
	if status, e := inspect(ctx, reader, r); status != "" || !errors.Is(e, sql.ErrNoRows) {
		t.Fatal("dirty read", e)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if status, e := inspect(ctx, reader, r); status != "held" || e != nil {
		t.Fatal("missing committed hold", e)
	}
	countRows(t, reader, r, 1, 6)
	checkReadFailures(t, reader, writer, r)
}
func checkReadFailures(t *testing.T, reader, writer *sql.DB, r Request) {
	t.Helper()
	ctx := t.Context()
	if _, e := inspect(ctx, reader, Request{}); !errors.Is(e, ErrPlan) {
		t.Fatal("invalid request")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, e := inspect(cancelled, reader, r); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	// Faults confined to this separate synthetic tenant.
	execLive(t, writer, "UPDATE fc_allocation SET cap_count=cap_count+1 WHERE tenant=? AND lvl=3", r.Tenant[:])
	if status, e := inspect(ctx, reader, r); status != "" || !errors.Is(e, ErrPlan) {
		t.Fatal("altered allocation", e)
	}
	execLive(t, writer, "DELETE FROM fc_allocation WHERE tenant=? AND lvl=3", r.Tenant[:])
	if status, e := inspect(ctx, reader, r); status != "" || !errors.Is(e, ErrPlan) {
		t.Fatal("partial allocation", e)
	}
}
