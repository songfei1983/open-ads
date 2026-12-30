//go:build projectionlive && financeprojection

package conversion

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/watermark"
)

func expectedSeal(id string, revision, tail uint64) watermark.SealBinding {
	start := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	return watermark.SealBinding{Tenant: id, Source: "dsp", Start: start, End: start.Add(24 * time.Hour), Revision: revision, Tail: tail}
}

func checkSeal(t *testing.T, d *sql.DB, id string) {
	t.Helper()
	a := orderAuthority{d, id}
	ctx := t.Context()
	v := expectedSeal(id, 2, 2)
	if a.current(ctx, v) {
		t.Fatal("ack alone sealed")
	}
	sealFaults(t, a, v)
	if err := a.closeDay(ctx, v); err != nil {
		t.Fatal(err)
	}
	if !a.current(ctx, v) {
		t.Fatal("missing closure")
	}
	for _, mutate := range []func(*watermark.SealBinding){
		func(x *watermark.SealBinding) { x.Source = "ssp" },
		func(x *watermark.SealBinding) { x.Tenant = "ffffffffffffffffffffffffffffffff" },
		func(x *watermark.SealBinding) { x.Start = x.Start.Add(time.Hour) },
		func(x *watermark.SealBinding) { x.Revision-- },
		func(x *watermark.SealBinding) { x.Tail++ },
	} {
		bad := v
		mutate(&bad)
		if a.current(ctx, bad) || a.closeDay(ctx, bad) == nil {
			t.Fatal("substituted seal")
		}
	}
	if !a.current(ctx, v) {
		t.Fatal("bad request changed closure")
	}
}

func verifyRestartSeal(t *testing.T, d *sql.DB, id string, valid bool) {
	t.Helper()
	a := orderAuthority{d, id}
	if a.current(t.Context(), expectedSeal(id, 2, 2)) || a.current(t.Context(), expectedSeal(id, 4, 3)) != valid {
		t.Fatal("restarted source accepted wrong revision")
	}
	t.Log("persistent DSP seal verified")
}

func sealFaults(t *testing.T, a orderAuthority, v watermark.SealBinding) {
	t.Helper()
	ctx := t.Context()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if a.closeDay(cancelled, v) == nil {
		t.Fatal("cancelled closure")
	}
	missing := orderAuthority{a.db, "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"}
	if missing.closeDay(ctx, expectedSeal(missing.tenant, 2, 2)) == nil {
		t.Fatal("absent stream")
	}
	execSQL(t, a.db, "CREATE TRIGGER reject_seal BEFORE UPDATE ON synthetic_stream FOR EACH ROW SIGNAL SQLSTATE '45000'")
	err := a.closeDay(ctx, v)
	execSQL(t, a.db, "DROP TRIGGER reject_seal")
	if err == nil || a.current(ctx, v) {
		t.Fatal("closure persisted on error")
	}
}
