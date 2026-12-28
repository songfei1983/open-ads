package lease

import (
	"encoding/hex"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

const dailyScope = contractItem + ":daily"
const totalScope = contractItem + ":lifetime"

func charge() SettlementParams {
	return SettlementParams{ReservationID: "bid-1", SourceEventKey: "source", Outcome: OutcomeBillable, ActualAmount: 13, Currency: " eur ",
		Demands: []Demand{{ScopeID: dailyScope, AmountMicros: 21}}, LeaseIDs: map[string]string{dailyScope: contractDaily, totalScope: contractTotal}}
}
func lockedGrant(t *testing.T, scope, status string, held int64) dbCall {
	t.Helper()
	item, err := hex.DecodeString(contractItem)
	if err != nil {
		t.Fatal(err)
	}
	return call("FROM budget_lease", item, scope, contractDay, time.Now().Add(time.Hour), true, held, status)
}
func chargePlan(t *testing.T) []dbCall {
	return []dbCall{call("BEGIN"), call("SELECT outcome"), lockedGrant(t, "daily", "active", 21),
		call("UPDATE budget_lease").bind(0, int64(21)),
		call("AND leased_micros >=").bind(0, int64(21)).bind(1, int64(13)).bind(4, "daily").bind(6, int64(21)),
		call("INSERT INTO budget_reservation_settlement").bind(6, string(OutcomeBillable)).bind(7, int64(21)).bind(8, int64(13)).bind(9, "EUR"),
		call("SELECT l.line_item_id", []byte{1}, []byte{2}, []byte{3}),
		call("INSERT INTO dsp_delivery_event").bind(6, []byte{3}).bind(8, []byte{1}).bind(10, "EUR").bind(11, int64(13)),
		call("INSERT INTO advertiser_spend_ledger").bind(4, []byte{3}).bind(7, int64(13)).bind(8, "EUR"), call("COMMIT")}
}
func TestChargeTransaction(t *testing.T) {
	run := func(s *SQLBudgetStore) error { return s.SettleReservation(t.Context(), charge()) }
	plan := chargePlan(t)
	if err := run(contractStore(t, plan...)); err != nil {
		t.Fatal(err)
	}
	verifyFailures(t, plan, run)
	for _, tc := range []struct {
		at   int
		step dbCall
		want error
	}{
		{2, call("FROM budget_lease"), ErrInvalidSettlement},
		{2, lockedGrant(t, "lifetime", "active", 21), ErrInvalidSettlement},
		{6, call("SELECT l.line_item_id"), ErrInvalidSettlement},
		{7, plan[7].fail(&mysql.MySQLError{Number: 1062}), ErrReservationConflict},
	} {
		calls := append(slices.Clone(plan[:tc.at]), tc.step, call("ROLLBACK"))
		if err := run(contractStore(t, calls...)); !errors.Is(err, tc.want) {
			t.Fatal(err)
		}
	}
}

func TestSettlementReplayDecision(t *testing.T) {
	same := call("SELECT outcome", string(OutcomeBillable), int64(13))
	different := call("SELECT outcome", string(OutcomeBillable), int64(14))
	conflict := call("'settlement_conflict'").bind(4, string(OutcomeBillable))
	plan := []dbCall{call("BEGIN"), different, conflict, call("COMMIT")}
	run := func(s *SQLBudgetStore) error { return s.SettleReservation(t.Context(), charge()) }
	if err := run(contractStore(t, plan...)); !errors.Is(err, ErrReservationConflict) {
		t.Fatal(err)
	}
	verifyFailures(t, plan, run)
	expired := lockedGrant(t, "daily", "expired", 21)
	insufficient := lockedGrant(t, "daily", "active", 20)
	late := call("INSERT INTO dsp_notice_quarantine").bind(5, "grace_expired")
	miss := call("SELECT outcome")
	for _, tc := range []struct {
		name  string
		steps []dbCall
		want  error
	}{
		{"replay", []dbCall{same, call("COMMIT")}, nil},
		{"spent during lock", []dbCall{miss, insufficient, same, call("COMMIT")}, nil},
		{"expired during lock", []dbCall{miss, expired, same, call("COMMIT")}, nil},
		{"short hold", []dbCall{miss, insufficient, miss, call("ROLLBACK")}, ErrInvalidSettlement},
		{"late", []dbCall{miss, expired, miss, call("ROLLBACK"), late}, ErrSettlementExpired},
		{"late persistence failure", []dbCall{miss, expired, miss, call("ROLLBACK"), late.fail(errStorage)}, errStorage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps := append([]dbCall{call("BEGIN")}, tc.steps...)
			if err := run(contractStore(t, steps...)); !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
		})
	}
}

func TestReceiptCollisionRequiresVerification(t *testing.T) {
	plan := chargePlan(t)[:6]
	plan[5] = plan[5].fail(&mysql.MySQLError{Number: 1062})
	for _, tc := range []struct {
		steps []dbCall
		want  error
	}{
		{[]dbCall{call("ROLLBACK"), call("BEGIN"), call("SELECT outcome", string(OutcomeBillable), int64(13)), call("COMMIT")}, nil},
		{[]dbCall{call("ROLLBACK"), call("BEGIN"), call("SELECT outcome"), call("ROLLBACK")}, ErrReservationConflict},
		{[]dbCall{call("ROLLBACK").fail(errStorage)}, errStorage},
		{[]dbCall{call("ROLLBACK"), call("BEGIN").fail(errStorage)}, errStorage},
	} {
		s := contractStore(t, append(plan, tc.steps...)...)
		if err := s.SettleReservation(t.Context(), charge()); !errors.Is(err, tc.want) {
			t.Fatal(err)
		}
	}
}

func TestAccountGuardAndUnderflow(t *testing.T) {
	plan := chargePlan(t)
	plan[4] = plan[4].missed()
	read := call("SELECT leased_micros", int64(20))
	quarantine := call("'leased_underflow'")
	retry := call("UPDATE budget_account").bind(0, int64(21)).bind(1, int64(13))
	steps := append(slices.Clone(plan[:5]), read, quarantine, retry)
	steps = append(steps, plan[5:]...)
	run := func(s *SQLBudgetStore) error { return s.SettleReservation(t.Context(), charge()) }
	if err := run(contractStore(t, steps...)); err != nil {
		t.Fatal(err)
	}
	for i := 5; i <= 7; i++ {
		failed := append(slices.Clone(steps[:i]), steps[i].fail(errStorage), call("ROLLBACK"))
		if err := run(contractStore(t, failed...)); !errors.Is(err, errStorage) {
			t.Fatal(err)
		}
	}
	missing := append(slices.Clone(plan[:5]), call("SELECT leased_micros"), call("ROLLBACK"))
	if err := run(contractStore(t, missing...)); !errors.Is(err, ErrInvalidSettlement) {
		t.Fatal(err)
	}
}

func TestRuntimePairFallback(t *testing.T) {
	p := charge()
	p.Demands = append(p.Demands, Demand{ScopeID: totalScope, AmountMicros: 21})
	proc := call("CALL settle_runtime_pair_v1", time.Now().Add(time.Hour)).bind(7, int64(21)).bind(8, int64(13)).bind(9, "EUR")
	plan := chargePlan(t)
	fast := append([]dbCall{call("BEGIN"), call("SELECT outcome"), proc}, plan[6:]...)
	run := func(s *SQLBudgetStore) error { return s.SettleReservation(t.Context(), p) }
	if err := run(contractStore(t, fast...)); err != nil {
		t.Fatal(err)
	}
	verifyFailures(t, fast, run)
	slow := append(slices.Clone(plan[:6]), lockedGrant(t, "lifetime", "active", 21), plan[3], call("AND leased_micros >=").bind(4, "lifetime"), call("INSERT INTO budget_reservation_settlement").bind(2, "lifetime"))
	slow = append(slow, plan[6:]...)
	for _, code := range []uint16{1305, 30001, 1062, 0} {
		failed := proc.fail(&mysql.MySQLError{Number: code})
		if code == 0 {
			failed = call("CALL settle_runtime_pair_v1", time.Unix(0, 0))
		}
		steps := append([]dbCall{call("BEGIN"), call("SELECT outcome"), failed, call("ROLLBACK")}, slow...)
		s := contractStore(t, steps...)
		if err := run(s); err != nil || s.pairUnavailable.Load() != (code == 1305) {
			t.Fatalf("code %d: %v", code, err)
		}
	}
}

func TestValkeyOnlyLossReceipt(t *testing.T) {
	p := charge()
	p.Outcome = OutcomeLoss
	p.ActualAmount = 0
	p.Currency = ""
	p.LeaseIDs[dailyScope] = "local"
	id := settlementLeaseID(p.ReservationID, dailyScope)
	plan := []dbCall{call("BEGIN"), call("SELECT outcome"), call("FROM budget_lease"), call("INSERT INTO budget_lease").bind(1, id).bind(5, int64(21)),
		call("UPDATE budget_account").bind(0, int64(21)).bind(1, int64(0)), call("INSERT INTO budget_reservation_settlement").bind(4, id).bind(8, int64(0)).bind(9, "USD"), call("COMMIT")}
	run := func(s *SQLBudgetStore) error { return s.SettleReservation(t.Context(), p) }
	if err := run(contractStore(t, plan...)); err != nil {
		t.Fatal(err)
	}
	verifyFailures(t, plan, run)
	p.Demands[0].ScopeID = "daily"
	p.LeaseIDs = map[string]string{"daily": "local"}
	if err := run(contractStore(t, append(slices.Clone(plan[:3]), call("ROLLBACK"))...)); !errors.Is(err, ErrInvalidSettlement) {
		t.Fatal(err)
	}
	p.LeaseIDs = nil
	if err := run(contractStore(t, append(slices.Clone(plan[:2]), call("ROLLBACK"))...)); !errors.Is(err, ErrInvalidSettlement) {
		t.Fatal(err)
	}
}

func TestWinNoticeHasNoCharge(t *testing.T) {
	p := WinNotice{BidID: "bid", LineItemID: contractItem, Currency: "USD"}
	plan := []dbCall{call("BEGIN"), chargePlan(t)[6], call("ON DUPLICATE KEY UPDATE received_at").bind(4, "bid").bind(10, "USD"), call("COMMIT")}
	run := func(s *SQLBudgetStore) error { return s.RecordWinNotice(t.Context(), p) }
	if err := run(contractStore(t, plan...)); err != nil {
		t.Fatal(err)
	}
	verifyFailures(t, plan, run)
	p.LineItemID = ""
	if err := run(contractStore(t, call("BEGIN"), call("ROLLBACK"))); !errors.Is(err, ErrInvalidSettlement) {
		t.Fatal(err)
	}
	p.BidID = ""
	if err := run(contractStore(t)); !errors.Is(err, ErrInvalidSettlement) {
		t.Fatal(err)
	}
}
