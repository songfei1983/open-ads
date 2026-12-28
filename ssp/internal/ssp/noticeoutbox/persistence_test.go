package noticeoutbox

import (
	"bytes"
	"database/sql/driver"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func noticeDB(t *testing.T) (*Store, sqlmock.Sqlmock) {
	t.Helper()
	db, m, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		m.ExpectClose()
		if err := db.Close(); err != nil {
			t.Error(err)
		}
		if err := m.ExpectationsWereMet(); err != nil {
			t.Error(err)
		}

	})
	s, err := NewStore(db, strings.Repeat("a", 32))
	if err != nil {
		t.Fatal(err)
	}
	return s, m
}

func TestOutcomeBatchFailure(t *testing.T) {
	for _, stage := range []string{"insert", "commit", "success"} {
		t.Run(stage, func(t *testing.T) {
			s, m := noticeDB(t)
			now := time.Now().UTC()
			fault := errors.New("driver failure")
			items := []Item{{NoticeID: "win", SigningSecret: []byte("key")}, {NoticeID: "loss", Reason: 102}}
			m.ExpectBegin()
			insert := func(id string, reason int, secret driver.Value) *sqlmock.ExpectedExec {
				return m.ExpectExec("INSERT INTO ssp_notice_outbox .* ON DUPLICATE KEY UPDATE notice_id = VALUES").WithArgs(s.Tenant(), id, "", "", "", "", reason, 0, false, secret, now, now, now)
			}
			insert("win", 0, []byte("key")).WillReturnResult(sqlmock.NewResult(0, 1))
			second := insert("loss", 102, nil)
			if stage == "insert" {
				second.WillReturnError(fault)
				m.ExpectRollback()
			} else {
				second.WillReturnResult(sqlmock.NewResult(0, 0))
				commit := m.ExpectCommit()
				if stage == "commit" {
					commit.WillReturnError(fault)
				}
			}
			n, err := s.Enqueue(t.Context(), items, now)
			if stage == "success" {
				if n != 2 || err != nil {
					t.Fatalf("accepted %d: %v", n, err)
				}
				return
			}
			var failure *enqueueError
			if n != 0 || !errors.Is(err, fault) || !errors.As(err, &failure) || failure.stage != stage {
				t.Fatalf("accepted %d: %v", n, err)
			}
		})
	}
}

func validClaim(i Item) bool {
	return i.AttemptCount == 4 && i.ReplaySafe && string(i.SigningSecret) == "key" && i.PriceMicros == 123
}

func TestNoticeLeaseContract(t *testing.T) {
	for _, stage := range []string{"count", "lost", "commit", "success"} {
		t.Run(stage, func(t *testing.T) {
			s, m := noticeDB(t)
			now := time.Now().UTC()
			tenant := s.Tenant()
			m.ExpectBegin()
			rows := sqlmock.NewRows(strings.Fields("id endpoint auction bid url reason price safe secret attempts")).AddRow("n", "e", "a", "b", "https://example.org", 0, 123, 1, []byte("key"), 4)
			m.ExpectQuery("FOR UPDATE SKIP LOCKED.*UNION ALL.*FOR UPDATE SKIP LOCKED").WithArgs(tenant, "pending", now, 20, tenant, "sending", now, 20, 20).WillReturnRows(rows).RowsWillBeClosed()
			update := m.ExpectExec("UPDATE ssp_notice_outbox SET status = 'sending', attempt_count = attempt_count .*").WithArgs(now.Add(time.Minute), now, tenant, "n")
			fault := errors.New("driver error")
			switch stage {
			case "count":
				update.WillReturnResult(sqlmock.NewErrorResult(fault))
				m.ExpectRollback()
			case "lost":
				update.WillReturnResult(sqlmock.NewResult(0, 0))
				m.ExpectRollback()
			default:
				update.WillReturnResult(sqlmock.NewResult(0, 1))
				commit := m.ExpectCommit()
				if stage == "commit" {
					commit.WillReturnError(fault)
				}
			}
			got, err := s.ClaimDue(t.Context(), now, 201, time.Minute)
			if stage != "success" {
				if got != nil || err == nil || (stage != "lost" && !errors.Is(err, fault)) {
					t.Fatalf("claim %v: %v", got, err)
				}
				return
			}
			if err != nil || len(got) != 1 {
				t.Fatalf("claim %v: %v", got, err)
			}
			if !validClaim(got[0]) {
				t.Fatalf("claim %v: %v", got, err)
			}
			m.ExpectExec("SET status = 'pending'.*status = 'sending' AND attempt_count =").WithArgs(nil, "deadline_exceeded", now, sqlmock.AnyArg(), tenant, "n", 5).WillReturnResult(sqlmock.NewResult(0, 0))
			if err := s.MarkRetry(t.Context(), got[0], 0, "deadline_exceeded", now); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestNoticeWritebackFailurePreservesHTTPOutcome(t *testing.T) {
	for _, tc := range []struct {
		code  int
		state string
		sent  bool
	}{{204, "delivered", true}, {429, "pending", false}, {403, "failed", false}} {
		t.Run(tc.state, func(t *testing.T) {
			s, m := noticeDB(t)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.code) }))
			defer server.Close()
			var logs bytes.Buffer
			sender := Sender{Store: s, Client: server.Client(), Logger: slog.New(slog.NewTextHandler(&logs, nil))}
			m.ExpectExec("SET status = '" + tc.state + "'.*status = 'sending' AND attempt_count =").WillReturnError(errors.New("private failure"))
			item := Item{NoticeID: "n", URLTemplate: server.URL + "/private", ReplaySafe: true}
			if sender.deliver(t.Context(), item) != tc.sent || !strings.Contains(logs.String(), "notice_id=n") || strings.Contains(logs.String(), "private") {
				t.Fatalf("unexpected outcome: %s", logs.String())
			}
		})
	}
}
