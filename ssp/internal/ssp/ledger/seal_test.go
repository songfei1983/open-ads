//go:build projectionlive && financeprojection

package ledger_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/identity/watermark"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
)

const sealTenant = "22222222222222222222222222222222"

func supplyDay(n uint64) watermark.SealBinding {
	day := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	return watermark.SealBinding{Tenant: sealTenant, Source: "ssp", Start: day, End: day.Add(24 * time.Hour), Revision: n, Tail: n}
}

func TestSupplySeal(t *testing.T) {
	requireProjection(t)
	_, db, _ := newStore(t)
	db.SetMaxOpenConns(1)
	s, err := ledger.NewStore(db, sealTenant)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if os.Getenv("PROJECTION_RESTART") == "yes" {
		if s.SyntheticDayCurrent(ctx, supplyDay(1)) || s.SyntheticDayCurrent(ctx, supplyDay(2)) || !s.SyntheticDayCurrent(ctx, supplyDay(3)) {
			t.Fatal("restart lost revision")
		}
		checkPayable(t, db, 2)
		t.Log("SSP revision 3 persisted")
		return
	}
	imp := sampleImpression(t)
	imp.OccurredAt = supplyDay(1).Start.Add(time.Hour)
	imp.PublisherID = strings.Repeat("a", 32)
	if _, err = s.RecordImpression(ctx, imp); err != nil {
		t.Fatal(err)
	}
	closeSupply(t, s, 1)
	rejectSubstitution(t, s)
	checkPayable(t, db, 1)
	checkClick(t, s, db)
	checkPayable(t, db, 1)
	imp.AuctionID = "auction-2"
	imp.OccurredAt = imp.OccurredAt.Add(time.Minute)
	rejectWrite(t, db, func() bool { _, err := s.RecordImpression(ctx, imp); return err != nil })
	if !s.SyntheticDayCurrent(ctx, supplyDay(2)) {
		t.Fatal("rollback changed seal")
	}
	if _, err = s.RecordImpression(ctx, imp); err != nil {
		t.Fatal(err)
	}
	closeSupply(t, s, 3)
	result, err := s.RecordImpression(ctx, imp)
	if err != nil || result.Status != "duplicate" || !s.SyntheticDayCurrent(ctx, supplyDay(3)) {
		t.Fatal("replay changed seal")
	}
	checkPayable(t, db, 2)
}

func checkPayable(t *testing.T, db *sql.DB, n int) {
	t.Helper()
	projectionCount(t, db, n, "SELECT COUNT(*) FROM publisher_payable_ledger WHERE tenant_id=UNHEX(?)", sealTenant)
	projectionCount(t, db, n*2500, "SELECT SUM(amount_micros) FROM publisher_payable_ledger WHERE tenant_id=UNHEX(?)", sealTenant)
}

func closeSupply(t *testing.T, s *ledger.Store, n uint64) {
	t.Helper()
	ctx := t.Context()
	day := supplyDay(n)
	if s.SyntheticDayCurrent(ctx, supplyDay(n-1)) || s.CloseSyntheticDay(ctx, day) == nil {
		t.Fatal("unconfirmed seal")
	}
	if err := projector(t, s).Step(ctx); err != nil {
		t.Fatal(err)
	}
	if s.SyntheticDayCurrent(ctx, day) {
		t.Fatal("ack auto-closed")
	}
	if err := s.CloseSyntheticDay(ctx, day); err != nil {
		t.Fatal(err)
	}
	if !s.SyntheticDayCurrent(ctx, day) {
		t.Fatal("missing closure")
	}
}

func rejectWrite(t *testing.T, db *sql.DB, f func() bool) {
	t.Helper()
	execProjection(t, db, "CREATE TRIGGER reject_seal_outbox BEFORE INSERT ON synthetic_event_outbox FOR EACH ROW SIGNAL SQLSTATE '45000'")
	rejected := f()
	execProjection(t, db, "DROP TRIGGER reject_seal_outbox")
	if !rejected {
		t.Fatal("expected rollback")
	}
}

func checkClick(t *testing.T, s *ledger.Store, db *sql.DB) {
	t.Helper()
	ctx := t.Context()
	// Pin only this test connection's database clock, not the server clock.
	execProjection(t, db, "SET timestamp=?", supplyDay(1).Start.Add(2*time.Hour).Unix())
	click := func() (string, bool, error) {
		return s.RecordClick(ctx, "auction-1", "bid-1", "1", strings.Repeat("b", 32))
	}
	rejectWrite(t, db, func() bool { _, _, err := click(); return err != nil })
	if !s.SyntheticDayCurrent(ctx, supplyDay(1)) {
		t.Fatal("failed click invalidated")
	}
	if _, dup, err := click(); err != nil || dup {
		t.Fatal("click", err)
	}
	closeSupply(t, s, 2)
	if _, dup, err := click(); err != nil || !dup || !s.SyntheticDayCurrent(ctx, supplyDay(2)) {
		t.Fatal("click replay")
	}
	execProjection(t, db, "SET timestamp=DEFAULT")
	data := analytics(t, "SELECT payload FROM synthetic_events WHERE tenant='"+sealTenant+"' AND JSONExtractString(payload,'event_type')='click' FORMAT TabSeparatedRaw")
	if len(data) == 0 || strings.Contains(string(data), strings.Repeat("b", 32)) || strings.Contains(string(data), "click_ref") || strings.Contains(string(data), "auction-1") {
		t.Fatal("click projection")
	}
}

func rejectSubstitution(t *testing.T, s *ledger.Store) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if s.CloseSyntheticDay(ctx, supplyDay(1)) == nil {
		t.Fatal("cancelled")
	}
	for _, change := range []func(*watermark.SealBinding){
		func(v *watermark.SealBinding) { v.Source = "dsp" },
		func(v *watermark.SealBinding) { v.Tenant = strings.Repeat("f", 32) },
		func(v *watermark.SealBinding) { v.End = v.End.Add(time.Minute) },
		func(v *watermark.SealBinding) { v.Revision++ },
		func(v *watermark.SealBinding) { v.Tail++ },
	} {
		bad := supplyDay(1)
		change(&bad)
		if s.SyntheticDayCurrent(t.Context(), bad) || s.CloseSyntheticDay(t.Context(), bad) == nil {
			t.Fatal("substituted binding")
		}
	}
}

func TestSupplyUnmatched(t *testing.T) {
	requireProjection(t)
	s, db, tenant := newStore(t)
	ctx := t.Context()
	db.SetMaxOpenConns(1)
	execProjection(t, db, "SET timestamp=?", supplyDay(1).Start.Add(2*time.Hour).Unix())
	imp := sampleImpression(t)
	imp.PublisherID = strings.Repeat("a", 32)
	imp.OccurredAt = supplyDay(1).Start.Add(time.Hour)
	if _, err := s.RecordImpression(ctx, imp); err != nil {
		t.Fatal(err)
	}
	p := projector(t, s)
	if err := p.Step(ctx); err != nil {
		t.Fatal(err)
	}
	day := supplyDay(1)
	day.Tenant = tenant
	execProjection(t, db, "CREATE TRIGGER reject_seal BEFORE UPDATE ON synthetic_stream FOR EACH ROW SIGNAL SQLSTATE '45000'")
	err := s.CloseSyntheticDay(ctx, day)
	execProjection(t, db, "DROP TRIGGER reject_seal")
	if err == nil || s.SyntheticDayCurrent(ctx, day) {
		t.Fatal("failed write sealed")
	}
	if err := s.CloseSyntheticDay(ctx, day); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.RecordClick(ctx, "unmatched", "bid-1", "1", strings.Repeat("b", 32)); err != nil {
		t.Fatal(err)
	}
	if err := p.Step(ctx); err != nil {
		t.Fatal(err)
	}
	wrong := supplyDay(2)
	wrong.Tenant = tenant
	if s.SyntheticDayCurrent(ctx, day) || s.CloseSyntheticDay(ctx, wrong) == nil {
		t.Fatal("unmatched click sealed")
	}
}

func TestSupplyClickMinimization(t *testing.T) {
	requireProjection(t)
	for _, field := range []string{"click_ref", "bid_id"} {
		t.Run(field, func(t *testing.T) {
			s, db, tenant := newStore(t)
			if _, _, err := s.RecordClick(t.Context(), "early", "bid", "1", randomID(t)); err != nil {
				t.Fatal(err)
			}
			execProjection(t, db, "UPDATE synthetic_event_outbox SET payload=JSON_SET(payload,?,'unexpected'),digest=UNHEX(SHA2(payload,256)) WHERE tenant_id=UNHEX(?)", "$."+field, tenant)
			if !errors.Is(projector(t, s).Step(t.Context()), ledger.ErrQuarantined) {
				t.Fatal("unapproved click fields accepted")
			}
			projectionCount(t, db, 0, "SELECT ack FROM synthetic_stream WHERE tenant_id=UNHEX(?)", tenant)
			if string(analytics(t, "SELECT count() FROM synthetic_raw WHERE tenant='"+tenant+"'")) != "0\n" {
				t.Fatal("unexpected remote rows")
			}
		})
	}
}
