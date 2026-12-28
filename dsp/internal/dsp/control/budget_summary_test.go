package control

import (
	"database/sql"
	"os"
	"strings"
	"testing"

	_ "github.com/go-sql-driver/mysql"
)

func TestGracePeriodBudgetSummary(t *testing.T) {
	dsn := os.Getenv("DSP_MARIADB_TEST_DSN")
	if dsn == "" {
		t.Skip("requires isolated MariaDB session")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	}()
	db.SetMaxOpenConns(1)
	tenant := strings.Repeat("a", 32)
	store, err := NewSQLStore(db, tenant)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		`CREATE TEMPORARY TABLE budget_account AS SELECT UNHEX(REPEAT('a',32)) tenant_id, UNHEX(REPEAT('c',32)) line_item_id, 'daily' budget_scope, UTC_DATE() period_start,'USD' currency,100 budget_limit_micros,0 spent_micros,100 leased_micros`,
		`CREATE TEMPORARY TABLE budget_lease AS SELECT tenant_id,line_item_id,budget_scope,period_start,TRUE runtime_managed,'active' status,80 held_micros,UTC_TIMESTAMP() - INTERVAL 1 MINUTE expires_at, TIMESTAMP('2099-01-01 12:00:00') settlement_grace_until FROM budget_account`,
		`INSERT INTO budget_lease SELECT tenant_id,line_item_id,budget_scope,period_start,TRUE,'active',20, UTC_TIMESTAMP() + INTERVAL 1 MINUTE, UTC_TIMESTAMP() + INTERVAL 16 MINUTE FROM budget_account`,
		`INSERT INTO budget_lease SELECT UNHEX(REPEAT('b',32)),line_item_id,budget_scope,period_start,TRUE,'active',40, UTC_TIMESTAMP() - INTERVAL 1 MINUTE, UTC_TIMESTAMP() + INTERVAL 8 MINUTE FROM budget_account`,
	} {
		if _, err := db.ExecContext(t.Context(), stmt); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := store.ListBudgets(t.Context())
	if err != nil || len(rows) != 1 || rows[0].GraceHeldMicros != 80 || rows[0].SpentMicros != 0 || rows[0].FirstReclaimAt == nil || rows[0].FirstReclaimAt.Year() != 2099 {
		t.Fatalf("%+v %v", rows, err)
	}
}
