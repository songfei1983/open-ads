package ledger

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestBillableLeaseFailures(t *testing.T) {
	for _, stage := range []string{"query", "scan", "stream", "update", "count", "lost", "commit", "claimed"} {
		t.Run(stage, func(t *testing.T) {
			s, m := ledgerDB(t)
			now := time.Now().UTC()
			fault := errors.New("driver fault")
			id, _ := encodeID(entryHex)
			m.ExpectBegin()
			query := m.ExpectQuery("published_at IS NULL .*FOR UPDATE SKIP LOCKED").WithArgs(s.tenant, now, 20)
			expectDueRows(m, s, query, stage, now, id, fault)
			if stage != "commit" && stage != "claimed" {
				m.ExpectRollback()
			}
			items, err := s.ClaimDue(t.Context(), now, 0, time.Minute)
			if stage != "claimed" {
				if items != nil || err == nil {
					t.Fatalf("partial claim: %+v %v", items, err)
				}
				if stage != "scan" && stage != "lost" && !errors.Is(err, fault) {
					t.Fatal(err)
				}
				return
			}
			want := OutboxItem{EventID: entryHex, SourceEventKey: "0001", DSPID: tenantHex, AuctionID: "a", BidID: "b", ImpID: "i", ReservationRef: "ref", BURLTarget: "https://example.org", AmountMicros: 71, Currency: "USD", OccurredAt: now, AttemptCount: 3}
			if err != nil || len(items) != 1 || items[0] != want {
				t.Fatalf("items %+v: %v", items, err)
			}
		})
	}
}

func expectClaimResult(m sqlmock.Sqlmock, claim *sqlmock.ExpectedExec, stage string, fault error) {
	switch stage {
	case "update":
		claim.WillReturnError(fault)
	case "count":
		claim.WillReturnResult(sqlmock.NewErrorResult(fault))
	case "lost":
		claim.WillReturnResult(sqlmock.NewResult(0, 0))
	default:
		claim.WillReturnResult(sqlmock.NewResult(0, 1))
		commit := m.ExpectCommit()
		if stage == "commit" {
			commit.WillReturnError(fault)
		}
	}
}

func TestBillableAttemptFence(t *testing.T) {
	s, m := ledgerDB(t)
	ctx := t.Context()
	item := OutboxItem{EventID: entryHex, AttemptCount: 7}
	id, _ := encodeID(entryHex)
	next := time.Now().UTC()
	const fence = ".*WHERE tenant_id = .* AND event_id = .* AND status = 'sending' AND attempt_count = .* AND published_at IS NULL"
	stale := sqlmock.NewResult(0, 0)
	m.ExpectExec("SET status = 'delivered'"+fence).WithArgs(sqlmock.AnyArg(), 204, s.tenant, id, 8).WillReturnResult(stale)
	if err := s.MarkDelivered(ctx, item, 204); err != nil {
		t.Fatal(err)
	}
	m.ExpectExec("SET status = 'pending'"+fence).WithArgs(503, "busy", next, s.tenant, id, 8).WillReturnResult(stale)
	if err := s.MarkRetry(ctx, item, 503, "busy", next); err != nil {
		t.Fatal(err)
	}
	fault := errors.New("write interrupted")
	m.ExpectExec("SET status = 'quarantined'"+fence).WithArgs(409, "conflict", s.tenant, id, 8).WillReturnError(fault)
	if err := s.MarkQuarantined(ctx, item, 409, "conflict"); !errors.Is(err, fault) {
		t.Fatal(err)
	}
	if err := s.MarkDelivered(ctx, OutboxItem{}, 204); err == nil {
		t.Fatal("invalid event accepted")
	}
}

func TestQuarantineDisposition(t *testing.T) {
	s, m := ledgerDB(t)
	ctx := t.Context()
	id, _ := encodeID(entryHex)
	const query = "UPDATE ssp_billable_outbox SET status = .* AND status = 'quarantined'"
	m.ExpectExec(query).WithArgs(OutboxRejected, sqlmock.AnyArg(), "reject", nil, s.tenant, id).WillReturnResult(sqlmock.NewResult(0, 1))
	if err := s.ResolveOutbox(ctx, entryHex, false, "reject"); err != nil {
		t.Fatal(err)
	}
	m.ExpectExec(query).WithArgs(OutboxDelivered, sqlmock.AnyArg(), "accept", sqlmock.AnyArg(), s.tenant, id).WillReturnResult(sqlmock.NewResult(0, 0))
	if err := s.ResolveOutbox(ctx, entryHex, true, "accept"); !errors.Is(err, ErrEntryNotFound) {
		t.Fatal(err)
	}
}

func TestOperatorProjections(t *testing.T) {
	s, m := ledgerDB(t)
	ctx := t.Context()
	now := time.Now().UTC().Truncate(time.Second)
	id, _ := encodeID(entryHex)
	out := sqlmock.NewRows(strings.Fields("event key dsp auction bid imp amount currency status attempts next code error url resolved reason"))
	out.AddRow(id, []byte{0, 2}, s.tenant, "a", "b", "i", 70, "USD", "rejected", 3, now, 409, "conflict", "https://example.org/path?secret=1", now, "reviewed")
	m.ExpectQuery("FROM ssp_billable_outbox WHERE tenant_id = .* AND status =").WithArgs(s.tenant, "rejected", 4).WillReturnRows(out)
	views, err := s.ListOutbox(ctx, "rejected", 4)
	if err != nil || len(views) != 1 {
		t.Fatalf("views %v: %v", views, err)
	}
	v := views[0]
	if v.TargetHost != "example.org" || v.ResolutionText != "reviewed" || v.ResolvedAt != now.Format(time.RFC3339) || v.EventID != entryHex {
		t.Fatalf("view %+v", v)
	}
	pay := sqlmock.NewRows(strings.Fields("entry source publisher auction imp type amount original currency occurred recorded"))
	pay.AddRow(id, id, s.tenant, "a", "i", "reversal", -40, s.tenant, "USD", now, now)
	m.ExpectQuery("FROM publisher_payable_ledger").WithArgs(s.tenant, 50).WillReturnRows(pay)
	entries, err := s.ListPayable(ctx, 201)
	if err != nil || len(entries) != 1 || entries[0].Reverses != tenantHex || entries[0].AmountMicros != -40 {
		t.Fatalf("entries %+v: %v", entries, err)
	}
	audit := sqlmock.NewRows(strings.Fields("audit entry original action amount reason actor request recorded"))
	audit.AddRow(id, id, s.tenant, "reversal", -40, "refund", "operator", nil, now)
	m.ExpectQuery("FROM publisher_payable_audit").WithArgs(s.tenant, 50).WillReturnRows(audit)
	trail, err := s.ListPayableAudit(ctx, 0)
	if err != nil || len(trail) != 1 || trail[0].Reverses != tenantHex || trail[0].RequestID != "" {
		t.Fatalf("audit %+v: %v", trail, err)
	}
}

func TestExportWindowAndNet(t *testing.T) {
	s, m := ledgerDB(t)
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.FixedZone("local", 9*3600))
	to := from.Add(24 * time.Hour)
	rows := sqlmock.NewRows(strings.Fields("publisher currency billable reversed count")).AddRow(s.tenant, "USD", 100, 40, 2).AddRow(s.tenant, "EUR", 50, 50, 2)
	m.ExpectQuery("occurred_at >= .* AND occurred_at < .* GROUP BY publisher_id, currency").WithArgs(s.tenant, from.UTC(), to.UTC()).WillReturnRows(rows)
	report, err := s.ExportPayable(t.Context(), from, to)
	if err != nil || len(report.Totals) != 2 || report.From != "2026-11-30T15:00:00Z" || report.To != "2026-12-01T15:00:00Z" {
		t.Fatalf("report %+v: %v", report, err)
	}
	if report.Totals[0].NetPayableMicros != 60 || report.Totals[1].NetPayableMicros != 0 || report.Totals[1].Currency != "EUR" {
		t.Fatalf("totals %+v", report.Totals)
	}
}

func expectDueRows(m sqlmock.Sqlmock, s *Store, query *sqlmock.ExpectedQuery, stage string, now time.Time, id []byte, fault error) {
	switch stage {
	case "query":
		query.WillReturnError(fault)
	default:
		rows := sqlmock.NewRows(strings.Fields("event source dsp auction bid imp ref url amount currency occurred attempts"))
		rows.AddRow(id, []byte{0, 1}, s.tenant, "a", "b", "i", "ref", "https://example.org", 71, "USD", now, 3)
		if stage == "scan" || stage == "stream" {
			rows.AddRow(id, nil, nil, "a", "b", "i", nil, "url", nil, "USD", now, 1)
			if stage == "stream" {
				rows.RowError(1, fault)
			}
			query.WillReturnRows(rows).RowsWillBeClosed()
			break
		}
		query.WillReturnRows(rows).RowsWillBeClosed()
		claim := m.ExpectExec("SET status = 'sending', attempt_count = attempt_count .* WHERE tenant_id = .* AND event_id =").WithArgs(now.Add(time.Minute), s.tenant, id)
		expectClaimResult(m, claim, stage, fault)
	}
}
