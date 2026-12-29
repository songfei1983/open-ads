//go:build consentlive && reportlive

package consent

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/songfei1983/open-ads/identity"
)

func metricFixture(t *testing.T, tenant string) (*Synthetic, *Synthetic, identity.ConsentScope) {
	t.Helper()
	ctx := t.Context()
	s, _, key := fixture(t)
	s.Tenant, s.Purpose, s.Provider, s.Recipient = tenant, "attribution", "synthetic", "dsp-report"
	s.RequestBinding = "order/" + strings.Repeat("c", 32)
	a, b := replica(t, s, key), replica(t, s, key)
	if err := a.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.GrantReport(ctx, s); err != nil {
		t.Fatal(err)
	}
	s.Purpose, s.Recipient = "measurement", "local-analytics"
	s.RequestBinding = "metrics/v1/USD/7d/" + s.RequestBinding + "/" + strings.Repeat("d", 32)
	if err := a.GrantMeasurement(ctx, s); err != nil {
		t.Fatal(err)
	}
	return a, b, s
}

func taskSQL(t *testing.T, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func checkTask(t *testing.T, a *Synthetic, s identity.ConsentScope, want string) {
	t.Helper()
	var tasks int
	var state, digest string
	err := a.db.QueryRowContext(t.Context(), `SELECT COUNT(*),COALESCE(MAX(state),''),COALESCE(MAX(scope_digest),'') FROM synthetic_withdrawal_task WHERE tenant=?`, s.Tenant).Scan(&tasks, &state, &digest)
	if err != nil {
		t.Fatal(err)
	}
	if want == "" && tasks == 0 {
		return
	}
	if tasks != 1 || state != want || digest != metricScope(s.Tenant, s.Recipient, metricSink, s.RequestBinding) {
		t.Fatal("unexpected task")
	}
	var count int
	err = a.db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM synthetic_withdrawal_task w JOIN synthetic_consent c USING(tenant,subject_ref,deny_epoch)
 WHERE w.tenant=? AND w.subject_ref=? AND w.action='erase_metrics' AND c.denied=1 AND c.deny_epoch=8 AND c.scope_bytes IS NULL AND c.measurement_bytes IS NULL`, s.Tenant, s.SubjectRef).Scan(&count)
	if err != nil || count != 1 {
		t.Fatal("tombstone and task diverged")
	}
}

func TestWithdrawalAtomic(t *testing.T) {
	a, b, s := metricFixture(t, "task-a")
	other, _, scope := metricFixture(t, "task-b")
	ctx := t.Context()
	send, err := a.PrepareReport(ctx, s, func() error { t.Fatal("dispatched after fence"); return nil })
	if err != nil {
		t.Fatal(err)
	}
	taskSQL(t, a.db, "CREATE TRIGGER reject_task BEFORE INSERT ON synthetic_withdrawal_task FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='test failure'")
	err = a.BeginDeny(ctx, s.SubjectRef)
	taskSQL(t, a.db, "DROP TRIGGER reject_task")
	if err == nil {
		t.Fatal("accepted failed enqueue")
	}
	checkTask(t, b, s, "")
	var n int
	err = b.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM synthetic_consent WHERE tenant=? AND deny_epoch=7 AND denied=0 AND measurement_bytes IS NOT NULL AND scope_bytes IS NOT NULL`, s.Tenant).Scan(&n)
	if err != nil || n != 1 {
		t.Fatal("partial revocation commit")
	}
	requireDenied(t, b, s)
	if send(ctx) == nil {
		t.Fatal("old admission survived")
	}
	if err := b.BeginDeny(ctx, s.SubjectRef); err != nil {
		t.Fatal(err)
	}
	checkTask(t, a, s, "pending")
	checkTask(t, other, scope, "")
	if _, _, err := other.Issue(ctx, scope); err != nil {
		t.Fatal("cross-tenant denial")
	}
}

func TestWithdrawalLostReply(t *testing.T) {
	a, b, s := metricFixture(t, "task-replay")
	ctx := t.Context()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if err := a.BeginDeny(r.Context(), s.SubjectRef); err != nil {
			t.Error(err)
		}
		panic(http.ErrAbortHandler)
	}))
	defer srv.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := srv.Client().Do(req)
	if err == nil {
		if e := res.Body.Close(); e != nil {
			t.Error(e)
		}
		t.Fatal("expected lost reply")
	}
	checkTask(t, b, s, "pending")
	taskSQL(t, b.db, "UPDATE synthetic_withdrawal_task SET state='confirmed' WHERE tenant=?", s.Tenant)
	results := make(chan error, 2)
	for _, node := range []*Synthetic{a, b} {
		go func() { results <- node.BeginDeny(ctx, s.SubjectRef) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	checkTask(t, b, s, "confirmed")
}

func TestWithdrawalBinding(t *testing.T) {
	a, b, s := metricFixture(t, "task-corrupt")
	ctx := t.Context()
	if err := b.commitWithdrawal(ctx, s.SubjectRef); err == nil {
		t.Fatal("withdrawal without intent")
	}
	taskSQL(t, a.db, "UPDATE synthetic_consent SET measurement_bytes='{}' WHERE tenant=?", s.Tenant)
	if err := a.BeginDeny(ctx, s.SubjectRef); err == nil {
		t.Fatal("corrupt scope accepted")
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	taskSQL(t, a.db, "UPDATE synthetic_consent SET measurement_bytes=? WHERE tenant=?", data, s.Tenant)
	taskSQL(t, a.db, "UPDATE synthetic_consent SET measurement_scope=REPEAT('0',64) WHERE tenant=?", s.Tenant)
	if err := a.BeginDeny(ctx, s.SubjectRef); err == nil {
		t.Fatal("corrupt target accepted")
	}
	requireDenied(t, b, s)
	checkTask(t, b, s, "")
	if err := b.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	requireDenied(t, b, s)
	if err := b.BeginDeny(ctx, strings.Repeat("e", 64)); err != nil {
		t.Fatal(err)
	}
	checkTask(t, b, s, "")
}

func TestWithdrawalConcurrent(t *testing.T) {
	a, b, s := metricFixture(t, "task-race")
	results := make(chan error, 2)
	start := make(chan struct{})
	for _, node := range []*Synthetic{a, b} {
		go func() { <-start; results <- node.BeginDeny(t.Context(), s.SubjectRef) }()
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	checkTask(t, b, s, "pending")
}
