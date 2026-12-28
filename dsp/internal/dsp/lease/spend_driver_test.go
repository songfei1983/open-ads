package lease

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func reversalPlan() []dbCall {
	return []dbCall{call("BEGIN"), call("FOR UPDATE", "billable", int64(100), "EUR", contractDay),
		call("SELECT l.entry_id"), call("SUM(-amount_micros)", int64(75)),
		call("INSERT INTO advertiser_spend_ledger").bind(3, int64(-25)).bind(5, contractDay),
		call("INSERT INTO advertiser_spend_audit").bind(4, int64(-25)).bind(5, "refund").bind(6, "finance-operator").bind(7, nil), call("COMMIT")}
}

func TestReversalAmountAndAudit(t *testing.T) {
	plan := reversalPlan()
	run := func(s *SQLBudgetStore) error {
		_, err := s.AppendSpendReversal(t.Context(), contractDaily, 25, "refund")
		return err
	}
	verifyFailures(t, plan, run, plan[2])
	if err := run(contractStore(t, plan...)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		steps []dbCall
		want  error
	}{
		{[]dbCall{call("FOR UPDATE")}, ErrSpendEntryNotFound},
		{[]dbCall{call("FOR UPDATE", "reversal", int64(-25), "EUR", contractDay)}, ErrInvalidSettlement},
		{[]dbCall{plan[1], plan[2], call("SUM(-amount_micros)", int64(76))}, ErrInvalidSettlement},
	} {
		steps := append([]dbCall{call("BEGIN")}, tc.steps...)
		if err := run(contractStore(t, append(steps, call("ROLLBACK"))...)); !errors.Is(err, tc.want) {
			t.Fatal(err)
		}
	}
	replay := []dbCall{plan[0], plan[1], call("SELECT l.entry_id", []byte{0xab}, int64(-25), "refund"), plan[6]}
	id, err := contractStore(t, replay...).AppendSpendReversal(t.Context(), contractDaily, 25, "refund")
	if id != "ab" || err != nil {
		t.Fatalf("%s %v", id, err)
	}
	replay[3] = plan[6].fail(errStorage)
	if err := run(contractStore(t, replay...)); !errors.Is(err, errStorage) {
		t.Fatal(err)
	}
}

func TestSpendReadModel(t *testing.T) {
	stamp := contractDay.In(time.FixedZone("east", 28800))
	ledger := call("FROM advertiser_spend_ledger", []byte{1}, []byte{2}, []byte{3}, []byte{4}, []byte{5}, "reversal", int64(-25), []byte{6}, "EUR", stamp, stamp).bind(1, int64(50))
	audit := call("FROM advertiser_spend_audit", []byte{7}, []byte{1}, []byte{6}, "reversal", int64(-25), "refund", "ops", nil, stamp).bind(1, int64(50))
	s := contractStore(t, ledger, audit)
	entries, err := s.ListSpendLedger(t.Context(), 201)
	if err != nil || len(entries) != 1 {
		t.Fatalf("%v %v", entries, err)
	}
	e := entries[0]
	if e.EntryID != "01" || e.SourceEvent != "02" || e.AdvertiserID != "03" || e.CampaignID != "04" || e.LineItemID != "05" || e.Reverses != "06" || e.AmountMicros != -25 || e.OccurredAt != contractDay.Format(time.RFC3339) {
		t.Fatalf("%+v", e)
	}
	checkReversalAudit(t, s, e)
}

func checkReversalAudit(t *testing.T, s *SQLBudgetStore, e SpendEntry) {
	t.Helper()
	audits, err := s.ListSpendAudit(t.Context(), 0)
	if err != nil || len(audits) != 1 {
		t.Fatalf("%v %v", audits, err)
	}
	a := audits[0]
	if a.EntryID != e.EntryID || a.Reverses != e.Reverses || a.AuditID != "07" || a.RequestID != "" || a.RecordedAt != e.RecordedAt || a.AmountMicros != e.AmountMicros {
		t.Fatalf("%+v", a)
	}
}

func TestSpendHandlerStorageOutcomes(t *testing.T) {
	plan := reversalPlan()
	plan[5] = call("INSERT INTO advertiser_spend_audit").bind(6, "service:dsp-admin").bind(7, "trace")
	const path = "/" + contractDaily + "/reversal"
	for _, tc := range []struct {
		suffix string
		steps  []dbCall
		status int
		body   string
	}{
		{"?limit=200", []dbCall{call("FROM advertiser_spend_ledger").bind(1, int64(200))}, 200, "[]"},
		{"/audit?limit=1", []dbCall{call("FROM advertiser_spend_audit").bind(1, int64(1))}, 200, "[]"},
		{"", []dbCall{call("FROM advertiser_spend_ledger").fail(errStorage)}, 503, "dependency_unavailable"},
		{"/audit", []dbCall{call("FROM advertiser_spend_audit").fail(errStorage)}, 503, "dependency_unavailable"},
		{"", []dbCall{call("FROM advertiser_spend_ledger", "malformed")}, 503, "dependency_unavailable"},
		{"/audit", []dbCall{call("FROM advertiser_spend_audit", "malformed")}, 503, "dependency_unavailable"},
		{path, plan, 201, contractDaily},
		{path, []dbCall{call("BEGIN").fail(errStorage)}, 503, "dependency_unavailable"},
		{path, []dbCall{call("BEGIN"), call("FOR UPDATE"), call("ROLLBACK")}, 404, "not_found"},
	} {
		method := http.MethodGet
		if tc.suffix == path {
			method = http.MethodPost
		}
		req := httptest.NewRequestWithContext(t.Context(), method, "/admin/v1/spend-ledger"+tc.suffix, strings.NewReader(`{"amount_micros":25,"reason":"refund"}`))
		req.Header.Set("Authorization", "Bearer test")
		req.Header.Set("X-Actor", " ops ")
		w := httptest.NewRecorder()
		w.Header().Set("X-Request-ID", "trace")
		NewAdminHandler(contractStore(t, tc.steps...), "test").ServeHTTP(w, req)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.body) || strings.Contains(w.Body.String(), errStorage.Error()) {
			t.Fatalf("%s: %d %s", tc.suffix, w.Code, w.Body)
		}
	}
}

func TestSpendActorFromCredential(t *testing.T) {
	for _, tc := range []struct{ admin, want string }{
		{"", "service:dsp-finance"}, {"admin", "service:dsp-finance"}, {"finance", "service:dsp-shared"},
	} {
		plan := reversalPlan()
		plan[5] = call("INSERT INTO advertiser_spend_audit").bind(6, tc.want)
		r := httptest.NewRequestWithContext(t.Context(), "POST", "/admin/v1/spend-ledger/"+contractDaily+"/reversal", strings.NewReader(`{"amount_micros":25,"reason":"refund"}`))
		r.Header.Set("Authorization", "Bearer finance")
		r.Header.Set("X-Actor", "forged")
		w := httptest.NewRecorder()
		NewAdminHandler(contractStore(t, plan...), tc.admin, "finance").ServeHTTP(w, r)
		if w.Code != 201 {
			t.Fatal(w.Body)
		}
	}
}

func TestReversalCommitConfirmation(t *testing.T) {
	plan := reversalPlan()
	plan[6] = plan[6].fail(errStorage)
	read := call("SELECT l.entry_id", []byte{0xab}, int64(-25), "refund")
	run := func(steps ...dbCall) (string, error) {
		return contractStore(t, steps...).reverseSpend(t.Context(), contractDaily, 25, "refund", "finance-operator", "", "key")
	}
	id, err := run(append(plan, read)...)
	if id != "ab" || err != nil {
		t.Fatal(id, err)
	}
	if _, err = run(append(plan, read.fail(errStorage))...); !errors.Is(err, errStorage) {
		t.Fatal(err)
	}
	if _, err = run(plan[0], plan[1], call("SELECT l.entry_id", []byte{0xab}, int64(-25), nil), call("ROLLBACK")); err == nil || errors.Is(err, errReversalConflict) {
		t.Fatal(err)
	}
	if _, err = run(plan[0], plan[1], plan[2], call("SUM(-amount_micros)", int64(1<<63-1)), call("ROLLBACK")); !errors.Is(err, ErrInvalidSettlement) {
		t.Fatal(err)
	}
}
