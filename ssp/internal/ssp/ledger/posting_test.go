package ledger

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/go-sql-driver/mysql"
)

const tenantHex = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const entryHex = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func ledgerDB(t *testing.T) (*Store, sqlmock.Sqlmock) {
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
	s, err := NewStore(db, tenantHex)
	if err != nil {
		t.Fatal(err)
	}
	return s, m
}

// captureID checks that related writes reuse the same generated binary ID.
type captureID struct{ value []byte }

func (c *captureID) Match(v driver.Value) bool {
	id, ok := v.([]byte)
	if !ok || len(id) != 16 {
		return false
	}
	if c.value == nil {
		c.value = bytes.Clone(id)
	}
	return bytes.Equal(c.value, id)
}

func TestPostingFaults(t *testing.T) {
	for _, stage := range []string{"delivery", "duplicate", "payable", "outbox", "commit", "accepted"} {
		t.Run(stage, func(t *testing.T) {
			s, m := ledgerDB(t)
			now := time.Now().UTC()
			imp := Impression{AuctionID: "a", BidID: "b", ImpID: "i", PublisherID: entryHex, PropertyID: entryHex, PlacementID: entryHex, DSPID: entryHex, AmountMicros: 71, Currency: "USD", OccurredAt: now, ReservationRef: "r", BURLTarget: "https://example.org/b"}
			id, _ := encodeID(entryHex)
			key := SourceEventKey(tenantHex, "a", "b", "i", EventTypeImpression, 1)
			payable := PayableIdempotencyKey(key)
			fault := errors.New("storage unavailable")
			event := new(captureID)
			anyArg := sqlmock.AnyArg()
			m.ExpectBegin()
			delivery := m.ExpectExec("INSERT INTO ssp_delivery_event").WithArgs(s.tenant, event, key[:], EventTypeImpression, "a", "b", "i", id, id, id, id, nil, "USD", 71, now, anyArg)
			switch stage {
			case "delivery":
				delivery.WillReturnError(fault)
				m.ExpectRollback()
			case "duplicate":
				delivery.WillReturnError(&mysql.MySQLError{Number: 1062})
				m.ExpectRollback()
				m.ExpectQuery("SELECT event_id FROM ssp_delivery_event").WithArgs(s.tenant, key[:]).WillReturnRows(sqlmock.NewRows([]string{"event_id"}).AddRow(id))
			default:
				delivery.WillReturnResult(sqlmock.NewResult(0, 1))
				ledger := m.ExpectExec("INSERT INTO publisher_payable_ledger").WithArgs(s.tenant, anyArg, payable[:], event, id, "a", "i", 71, "USD", 1, now, anyArg)
				if stage == "payable" {
					ledger.WillReturnError(fault)
					m.ExpectRollback()
					break
				}
				ledger.WillReturnResult(sqlmock.NewResult(0, 1))
				out := m.ExpectExec("INSERT INTO ssp_billable_outbox").WithArgs(s.tenant, event, key[:], id, "a", "b", "i", []byte("r"), imp.BURLTarget, 71, "USD", now, anyArg)
				if stage == "outbox" {
					out.WillReturnError(fault)
					m.ExpectRollback()
					break
				}
				out.WillReturnResult(sqlmock.NewResult(0, 1))
				commit := m.ExpectCommit()
				if stage == "commit" {
					commit.WillReturnError(fault)
				}
			}
			got, err := s.RecordImpression(t.Context(), imp)
			want := ImpressionResult{}
			switch stage {
			case "accepted":
				want = ImpressionResult{hex.EncodeToString(event.value), "accepted"}
			case "duplicate":
				want = ImpressionResult{entryHex, "duplicate"}
			default:
				if !errors.Is(err, fault) {
					t.Fatalf("lost cause: %v", err)
				}
			}
			if got != want || (want.Status != "" && err != nil) {
				t.Fatalf("booking %+v: %v", got, err)
			}
		})
	}
}

type refundHistory struct {
	balance int64
	replay  bool
	reads   int
}

func (h *refundHistory) lookup(context.Context, [32]byte) ([]byte, bool, error) {
	if h.replay {
		return []byte("existing"), true, nil
	}
	return nil, false, nil
}
func (h *refundHistory) reversedMicros(context.Context) (int64, error) {
	h.reads++
	return h.balance, nil
}

func TestReversalRemainingBalance(t *testing.T) {
	for _, tc := range []struct {
		amount, used, request int64
		replay, reject        bool
	}{
		{100, 100, 100, true, false}, {100, 100, 1, false, true}, {100, -1, 1, false, true}, {100, 101, 1, false, true},
		{math.MaxInt64, 1, math.MaxInt64, false, true}, {math.MaxInt64, 1, math.MaxInt64 - 1, false, false},
	} {
		h := &refundHistory{balance: tc.used, replay: tc.replay}
		id, replay, err := checkReversal(t.Context(), h, [32]byte{}, tc.amount, tc.request)
		if replay != tc.replay || errors.Is(err, ErrReversalRejected) != tc.reject || (!tc.reject && err != nil) {
			t.Fatalf("%+v: replay %v err %v", tc, replay, err)
		}
		if replay && (string(id) != "existing" || h.reads != 0) {
			t.Fatal("replay must bypass balance read")
		}
	}
}

func TestReversalTransaction(t *testing.T) {
	for _, stage := range []string{"missing", "wrong type", "lookup", "replay", "sum", "insert", "audit", "commit", "success"} {
		t.Run(stage, func(t *testing.T) {
			testReversalStage(t, stage)
		})
	}
}

func testReversalStage(t *testing.T, stage string) {
	s, m := ledgerDB(t)
	original, _ := encodeID(entryHex)
	now := time.Now().UTC()
	fault := errors.New("driver fault")
	kind := "billable"
	if stage == "wrong type" {
		kind = "reversal"
	}
	m.ExpectBegin()
	rows := sqlmock.NewRows(strings.Fields("type amount currency publisher auction imp version occurred"))
	if stage != "missing" {
		rows.AddRow(kind, 100, "USD", original, "a", "i", 3, now)
	}
	m.ExpectQuery("FROM publisher_payable_ledger .* FOR UPDATE").WithArgs(s.tenant, original).WillReturnRows(rows)
	key := reversalKey(original, 40, "refund")
	entry := new(captureID)
	wantErr := fault
	switch stage {
	case "missing":
		wantErr = ErrEntryNotFound
	case "wrong type":
		wantErr = ErrReversalRejected
	default:
		lookup := m.ExpectQuery("SELECT entry_id FROM publisher_payable_ledger").WithArgs(s.tenant, key[:])
		if stage == "lookup" {
			lookup.WillReturnError(fault)
			break
		}
		prior := sqlmock.NewRows([]string{"entry_id"})
		if stage == "replay" {
			lookup.WillReturnRows(prior.AddRow(s.tenant))
			m.ExpectCommit()
			wantErr = nil
			break
		}
		lookup.WillReturnRows(prior)
		sum := m.ExpectQuery("SELECT COALESCE").WithArgs(s.tenant, original)
		if stage == "sum" {
			sum.WillReturnError(fault)
			break
		}
		sum.WillReturnRows(sqlmock.NewRows([]string{"sum"}).AddRow(60))
		wantErr = expectRefundWrites(m, s, stage, original, key, entry, now, fault)
	}
	if wantErr != nil && stage != "commit" {
		m.ExpectRollback()
	}
	got, err := s.AppendPayableReversal(t.Context(), Reversal{EntryID: entryHex, Reason: "refund", AmountMicros: 40})
	want := ""
	if stage == "success" {
		want = hex.EncodeToString(entry.value)
	}
	if stage == "replay" {
		want = tenantHex
	}
	if got != want || !errors.Is(err, wantErr) {
		t.Fatalf("reversal %q: %v, want %q %v", got, err, want, wantErr)
	}
}

func expectRefundWrites(m sqlmock.Sqlmock, s *Store, stage string, original []byte, key [32]byte, entry *captureID, now time.Time, fault error) error {
	insert := m.ExpectExec("INSERT INTO publisher_payable_ledger").WithArgs(s.tenant, entry, key[:], -40, original, 3, now, sqlmock.AnyArg(), s.tenant, original)
	if stage == "insert" {
		insert.WillReturnError(fault)
		return fault
	}
	insert.WillReturnResult(sqlmock.NewResult(0, 1))
	audit := m.ExpectExec("INSERT INTO publisher_payable_audit").WithArgs(s.tenant, sqlmock.AnyArg(), entry, original, -40, "refund", "finance-operator", nil, sqlmock.AnyArg())
	if stage == "audit" {
		audit.WillReturnError(fault)
		return fault
	}
	audit.WillReturnResult(sqlmock.NewResult(0, 1))
	commit := m.ExpectCommit()
	if stage == "commit" {
		commit.WillReturnError(fault)
		return fault
	}
	return nil
}
