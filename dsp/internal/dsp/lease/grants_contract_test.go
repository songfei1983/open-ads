package lease

import (
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
)

func TestRuntimeBudgetPrecision(t *testing.T) {
	for hour := 0; hour < 24; hour++ {
		now := contractDay.Add(time.Duration(hour) * time.Hour).In(time.FixedZone("west", -7*3600))
		// MaxInt64 = 24 * 384307168202282325 + 7.
		n := int64(hour + 1)
		if got, want := hourlyLimit(math.MaxInt64, now), 384307168202282325*n+7*n/24; got != want {
			t.Fatalf("hour %d: %d want %d", hour, got, want)
		}
	}
	s := contractStore(t)
	for _, amount := range []domain.Micros{0, -1, maxLuaSafeMicros + 1} {
		if _, err := s.AllocateRuntimeGrants(t.Context(), contractItem, "worker", "request", amount, contractDay); !errors.Is(err, ErrInvalidLease) {
			t.Fatal(err)
		}
	}
}

func TestRuntimeGrantDailyRollover(t *testing.T) {
	const lookup = "lease_id IN"
	const lock = "SELECT budget_limit_micros, spent_micros"
	plan := make([]dbCall, 0, 14)
	plan = append(plan, call("BEGIN"), call(lookup), call(lock).bind(2, "daily"), call("SELECT payload", []byte(`{"Active":true,"Currency":"EUR"}`)),
		call("ORDER BY period_start DESC", int64(2400)), call("INSERT INTO budget_account").bind(2, contractDay).bind(3, "EUR").bind(4, int64(2400)),
		call(lock, int64(2400), int64(60), int64(21)), call(lock, int64(300), int64(200), int64(79)).bind(2, "lifetime"), call(lookup))
	expires := contractDay.Add(30 * time.Second)
	for _, scope := range []string{"daily", "lifetime"} {
		plan = append(plan, call("UPDATE budget_account").bind(0, int64(19)).bind(3, scope),
			call("INSERT INTO budget_lease").bind(3, scope).bind(5, "worker").bind(6, int64(19)).bind(7, int64(19)).bind(8, expires.Add(15*time.Minute)).bind(9, expires))
	}
	plan = append(plan, call("COMMIT"))
	run := func(s *SQLBudgetStore) ([]LeaseGrant, error) {
		return s.AllocatePacedRuntimeGrants(t.Context(), contractItem, "worker", "request", maxLuaSafeMicros, contractDay)
	}
	grants, err := run(contractStore(t, plan...))
	if err != nil || len(grants) != 2 || grants[0].LeaseID == grants[1].LeaseID {
		t.Fatalf("%+v %v", grants, err)
	}
	for i, g := range grants {
		if g.Available != 19 || g.Held != 0 || g.ScopeID != contractItem+[]string{":daily", ":lifetime"}[i] || !g.ExpiresAt.Equal(expires) {
			t.Fatalf("%+v", g)
		}
	}
	verifyFailures(t, plan, func(s *SQLBudgetStore) error { _, err := run(s); return err })
}

func TestRuntimeReplayAndExhaustion(t *testing.T) {
	lookup := call("lease_id IN")
	lock := call("SELECT budget_limit_micros", int64(99), int64(80), int64(20))
	prior := lookup
	prior.rows = [][]driver.Value{{[]byte{1}, "daily", int64(7), contractDay, contractDay, contractDay}, {[]byte{2}, "lifetime", int64(7), contractDay, contractDay, contractDay}}
	partial := prior
	partial.rows = partial.rows[:1]
	for _, tc := range []struct {
		name  string
		steps []dbCall
		want  error
	}{
		{"before locks", []dbCall{prior, call("COMMIT")}, nil},
		{"after locks", []dbCall{lookup, lock, lock, prior, call("COMMIT")}, nil},
		{"partial", []dbCall{partial, call("ROLLBACK")}, ErrInvalidLease},
		{"overdrawn", []dbCall{lookup, lock, lock, lookup, call("ROLLBACK")}, ErrInsufficientBudget},
		{"missing total", []dbCall{lookup, lock, call("SELECT budget_limit_micros"), call("ROLLBACK")}, ErrInsufficientBudget},
		{"inactive", []dbCall{lookup, call("SELECT budget_limit_micros"), call("SELECT payload", []byte(`{"DailyBudgetMicros":99}`)), call("ROLLBACK")}, ErrInsufficientBudget},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := contractStore(t, append([]dbCall{call("BEGIN")}, tc.steps...)...)
			got, err := s.AllocateRuntimeGrants(t.Context(), contractItem, "owner", "retry", 10, contractDay)
			if !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
			if err == nil && (len(got) != 2 || got[0].Available != 7 || got[1].LeaseID != "02") {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func TestRenewAndClaimRuntime(t *testing.T) {
	midnight := contractDay.Add(24 * time.Hour)
	now := midnight.Add(-time.Second)
	grants := []LeaseGrant{{LeaseID: contractDaily, PeriodStart: contractDay, Available: 9}, {LeaseID: contractTotal, Available: 8}}
	step := call("UPDATE budget_lease").bind(0, midnight).bind(1, midnight.Add(15*time.Minute)).bind(4, "owner").bind(5, now)
	plan := []dbCall{call("BEGIN"), step, step, call("COMMIT")}
	run := func(s *SQLBudgetStore) ([]LeaseGrant, error) {
		return s.RenewRuntimeGrants(t.Context(), grants, "owner", now)
	}
	got, err := run(contractStore(t, plan...))
	if err != nil || len(got) != 2 || got[1].Available != 8 || !got[0].ExpiresAt.Equal(midnight) || !grants[0].ExpiresAt.IsZero() {
		t.Fatalf("%+v %v", got, err)
	}
	verifyFailures(t, plan, func(s *SQLBudgetStore) error { _, err := run(s); return err })
	if got, err := run(contractStore(t, call("BEGIN"), step, step.missed(), call("ROLLBACK"))); got != nil || !errors.Is(err, ErrInvalidLease) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := contractStore(t).RenewRuntimeGrants(t.Context(), grants, "owner", midnight); !errors.Is(err, ErrInvalidLease) {
		t.Fatal(err)
	}
	id, err := hex.DecodeString(contractDaily)
	if err != nil {
		t.Fatal(err)
	}
	claim := call("runtime_install_attempted = FALSE").bind(1, id)
	s := contractStore(t, claim, claim.missed(), claim.fail(errStorage))
	for i, want := range []error{nil, nil, errStorage} {
		ok, err := s.ClaimRuntimeInstall(t.Context(), contractDaily)
		if ok != (i == 0) || !errors.Is(err, want) {
			t.Fatalf("%t %v", ok, err)
		}
	}
}

func TestAllocateUnmanagedLease(t *testing.T) {
	now := contractDay.Add(time.Hour)
	account := call("INSERT INTO budget_account").bind(2, "daily").bind(3, contractDay).bind(4, "USD").bind(5, int64(100))
	s := contractStore(t, account, account.fail(errStorage))
	for _, want := range []error{nil, errStorage} {
		if err := s.EnsureAccount(t.Context(), contractItem, "", now, "?", 100); !errors.Is(err, want) {
			t.Fatal(err)
		}
	}
	read := call("FOR UPDATE", int64(100), int64(32), int64(61), int64(1))
	plan := []dbCall{call("BEGIN"), read, call("UPDATE budget_account").bind(0, int64(7)), call("INSERT INTO budget_lease").bind(3, "daily").bind(6, int64(7)), call("COMMIT")}
	run := func(s *SQLBudgetStore) (LeaseGrant, error) {
		return s.AllocateLease(t.Context(), contractItem, " DAILY ", now, "owner", 12, time.Minute)
	}
	g, err := run(contractStore(t, plan...))
	if err != nil || g.Available != 7 || g.Held != 0 || g.ScopeID != contractItem+":daily" || domain.ValidateUUID32(g.LeaseID) != nil {
		t.Fatalf("%+v %v", g, err)
	}
	verifyFailures(t, plan, func(s *SQLBudgetStore) error { _, err := run(s); return err })
	for _, row := range []dbCall{call("FOR UPDATE"), call("FOR UPDATE", int64(100), int64(32), int64(68), int64(2))} {
		if _, err := run(contractStore(t, call("BEGIN"), row, call("ROLLBACK"))); !errors.Is(err, ErrInsufficientBudget) {
			t.Fatal(err)
		}
	}
}

func TestReclaimChecksLockedBalance(t *testing.T) {
	scan := call("SELECT lease_id FROM budget_lease", []byte{1})
	lock := call("FOR UPDATE", []byte{9}, "daily", contractDay, int64(100), int64(30), true)
	update := call("UPDATE budget_account").bind(0, int64(30))
	expire := call("SET status='expired'")
	plan := []dbCall{call("BEGIN"), lock, update, expire, call("COMMIT")}
	verifyFailures(t, plan, func(s *SQLBudgetStore) error {
		_, err := s.reclaimExpiredLease(t.Context(), []byte{1}, contractDay)
		return err
	})
	scan.rows = append(scan.rows, []driver.Value{[]byte{2}}, []driver.Value{[]byte{3}}, []driver.Value{[]byte{4}})
	calls := append([]dbCall{scan}, plan...)
	calls = append(calls, call("BEGIN"), call("FOR UPDATE").bind(1, []byte{2}), call("ROLLBACK"),
		call("BEGIN"), call("FOR UPDATE", []byte{9}, "daily", contractDay, int64(100), int64(30), false),
		call("UPDATE budget_account").bind(0, int64(70)), expire, call("COMMIT"),
		call("BEGIN"), lock, update.fail(errStorage), call("ROLLBACK"))
	n, err := contractStore(t, calls...).ReclaimExpiredLeases(t.Context(), contractDay)
	if n != 2 || !errors.Is(err, errStorage) {
		t.Fatalf("reclaimed %d, %v", n, err)
	}
}
