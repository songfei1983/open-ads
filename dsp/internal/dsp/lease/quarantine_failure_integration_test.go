package lease_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
)

var errQuarantineStorage = errors.New("synthetic quarantine storage failure")

// Only quarantine writes/commits fail; all reads and financial transactions use MariaDB.
type quarantineConnector struct {
	driver.Connector
	mode *atomic.Int32
}

func (c quarantineConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return quarantineConn{conn, c.mode}, nil
}

type quarantineConn struct {
	driver.Conn
	mode *atomic.Int32
}

func (c quarantineConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if c.mode.Load() == 1 && strings.Contains(query, "INSERT INTO dsp_notice_quarantine") {
		return nil, errQuarantineStorage
	}
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, query, args)
}

func (c quarantineConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return quarantineTx{tx, c.mode}, nil
}

type quarantineTx struct {
	driver.Tx
	mode *atomic.Int32
}

func (tx quarantineTx) Commit() error {
	if tx.mode.Load() == 2 {
		if err := tx.Rollback(); err != nil {
			return err
		}
		return errQuarantineStorage
	}
	return tx.Tx.Commit()
}

func TestQuarantineStorageFailureRemainsRetryable(t *testing.T) {
	for _, tc := range []struct {
		name string
		late bool
		mode int32
	}{
		{"conflict insert", false, 1}, {"late insert", true, 1}, {"conflict commit", false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := newIntegrationDB(t)
			ctx := context.Background()
			tenant, params, terminal := seedQuarantineFailure(t, ctx, db, tc.late)
			var mode atomic.Int32
			failingStore := newFailingStore(t, params.TenantID, &mode)
			before := financialFacts(t, ctx, db, tenant)
			mode.Store(tc.mode)
			err := failingStore.SettleReservation(ctx, params)
			if !errors.Is(err, errQuarantineStorage) || errors.Is(err, terminal) {
				t.Fatalf("storage failure became business terminal: %v", err)
			}
			if financialFacts(t, ctx, db, tenant) != before {
				t.Fatal("failed quarantine changed financial facts")
			}
			var rows int
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dsp_notice_quarantine WHERE tenant_id=?`, tenant).Scan(&rows); err != nil {
				t.Fatal(err)
			}
			if rows != 0 {
				t.Fatal("failed quarantine unexpectedly persisted")
			}
			mode.Store(0)
			for range 2 {
				if err := failingStore.SettleReservation(ctx, params); !errors.Is(err, terminal) {
					t.Fatalf("retry did not persist business terminal: %v", err)
				}
			}
			if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM dsp_notice_quarantine WHERE tenant_id=?`, tenant).Scan(&rows); err != nil {
				t.Fatal(err)
			}
			if rows != 1 || financialFacts(t, ctx, db, tenant) != before {
				t.Fatal("retry lost idempotent quarantine/financial invariants")
			}
		})
	}
}

func seedQuarantineFailure(t *testing.T, ctx context.Context, db *sql.DB, late bool) ([]byte, lease.SettlementParams, error) {
	t.Helper()
	tenant, advertiser, campaign, line := randomHex(t, 16), randomHex(t, 16), randomHex(t, 16), randomHex(t, 16)
	seedLineItem(t, ctx, db, tenant, advertiser, campaign, line, "USD")
	tenantID, lineID := hex.EncodeToString(tenant), hex.EncodeToString(line)
	store, err := lease.NewSQLBudgetStore(db, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if err := store.EnsureAccount(ctx, lineID, "daily", now, "USD", 10_000_000); err != nil {
		t.Fatal(err)
	}
	grant, err := store.AllocateLease(ctx, lineID, "daily", now, "quarantine-test", 2500, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	params := lease.SettlementParams{TenantID: tenantID, ReservationID: randomUUIDString(t), Outcome: lease.OutcomeBillable,
		ActualAmount: 2500, Currency: "USD", SourceEventKey: hex.EncodeToString(randomHex(t, 32)),
		Demands: []lease.Demand{{ScopeID: grant.ScopeID, AmountMicros: 2500}}, LeaseIDs: map[string]string{grant.ScopeID: grant.LeaseID},
		EventID: randomUUIDString(t), AuctionID: "quarantine-storage", BidID: "quarantine-storage", ImpID: "1", OccurredAt: now}
	terminal := lease.ErrReservationConflict
	if late {
		terminal = lease.ErrSettlementExpired
		if _, err := db.ExecContext(ctx, `UPDATE budget_lease SET settlement_grace_until=? WHERE tenant_id=? AND lease_id=UNHEX(?)`, now.Add(-time.Minute), tenant, grant.LeaseID); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := store.SettleReservation(ctx, params); err != nil {
			t.Fatal(err)
		}
		params.Outcome, params.ActualAmount = lease.OutcomeLoss, 0
	}
	return tenant, params, terminal
}

func newFailingStore(t *testing.T, tenantID string, mode *atomic.Int32) *lease.SQLBudgetStore {
	t.Helper()
	cfg, err := mysql.ParseDSN(os.Getenv("DSP_MARIADB_TEST_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		t.Fatal(err)
	}
	failingDB := sql.OpenDB(quarantineConnector{connector, mode})
	t.Cleanup(func() { closeTestResource(t, failingDB) })
	failingStore, err := lease.NewSQLBudgetStore(failingDB, tenantID)
	if err != nil {
		t.Fatal(err)
	}
	return failingStore
}

func financialFacts(t *testing.T, ctx context.Context, db *sql.DB, tenant []byte) [3]int64 {
	t.Helper()
	var values [3]int64
	if err := db.QueryRowContext(ctx, `SELECT spent_micros,leased_micros,(SELECT COUNT(*) FROM advertiser_spend_ledger WHERE tenant_id=?) FROM budget_account WHERE tenant_id=?`, tenant, tenant).Scan(&values[0], &values[1], &values[2]); err != nil {
		t.Fatal(err)
	}
	return values
}
