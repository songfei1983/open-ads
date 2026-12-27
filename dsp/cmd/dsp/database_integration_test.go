//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"io"
	"math"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
)

func TestDatabaseParametersPreserveValuesWithoutPerCallPrepare(t *testing.T) {
	db, driverConfig := integrationDatabase(t)
	defer closeDatabaseTest(t, db)
	legacyConfig := driverConfig.Clone()
	legacyConfig.InterpolateParams = false
	legacyConfig.Collation = "utf8mb4_general_ci"
	legacy, err := sql.Open("mysql", legacyConfig.FormatDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer closeDatabaseTest(t, legacy)
	ctx := t.Context()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDatabaseTest(t, conn)
	legacyConn, err := legacy.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer closeDatabaseTest(t, legacyConn)
	checkDatabaseSessions(t, db, conn)
	var label string
	var before, after int64
	if err := conn.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Com_stmt_prepare'").Scan(&label, &before); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"DEFAULT", "'NO_BACKSLASH_ESCAPES'"} {
		t.Run(mode, func(t *testing.T) {
			checkSQLMode(ctx, t, mode, conn, legacyConn)
		})
	}
	if _, err := conn.ExecContext(ctx, "SET SESSION sql_mode=DEFAULT"); err != nil {
		t.Fatal(err)
	}
	if err := conn.QueryRowContext(ctx, "SHOW SESSION STATUS LIKE 'Com_stmt_prepare'").Scan(&label, &after); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Fatal("one-shot parameter queries still prepared statements")
	}
}

func checkDatabaseSessions(t *testing.T, db *sql.DB, first *sql.Conn) {
	t.Helper()
	// Keep the first connection leased so the pool has to initialize another session.
	second, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer closeDatabaseTest(t, second)
	for i, conn := range []*sql.Conn{first, second} {
		var client, connection, results, collation string
		row := conn.QueryRowContext(t.Context(), "SELECT @@character_set_client, @@character_set_connection, @@character_set_results, @@collation_connection")
		if err := row.Scan(&client, &connection, &results, &collation); err != nil {
			t.Fatal(err)
		}
		if client != "utf8mb4" || connection != "utf8mb4" || results != "utf8mb4" || collation != "utf8mb4_general_ci" {
			t.Errorf("session %d: client=%q connection=%q results=%q collation=%q, want utf8mb4 with utf8mb4_general_ci", i+1, client, connection, results, collation)
		}
	}
}

func closeDatabaseTest(t *testing.T, c io.Closer) {
	t.Helper()
	if err := c.Close(); err != nil {
		t.Error(err)
	}
}

func integrationDatabase(t *testing.T) (*sql.DB, *mysql.Config) {
	t.Helper()
	dsn := os.Getenv("DSP_MARIADB_TEST_DSN")
	if dsn == "" {
		t.Skip("DSP_MARIADB_TEST_DSN is not set")
	}
	driverConfig, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatal("invalid integration database configuration")
	}
	host, port, err := net.SplitHostPort(driverConfig.Addr)
	if err != nil {
		t.Fatal("invalid integration database address")
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal("invalid integration database port")
	}
	db, err := openDatabase(&config.Config{DBHost: host, DBPort: number, DBUser: driverConfig.User, DBPassword: driverConfig.Passwd, DBName: driverConfig.DBName})
	if err != nil {
		t.Fatal(err)
	}
	return db, driverConfig
}

func checkSQLMode(ctx context.Context, t *testing.T, mode string, conn, legacyConn *sql.Conn) {
	t.Helper()
	// Modes are constants; data continues to use bound parameters.
	if _, err := conn.ExecContext(ctx, "SET SESSION sql_mode="+mode); err != nil {
		t.Fatal(err)
	}
	if _, err := legacyConn.ExecContext(ctx, "SET SESSION sql_mode="+mode); err != nil {
		t.Fatal(err)
	}
	wantBytes := []byte{0, 1, 255, 39, 92}
	wantText := "O'Reilly\\?; -- \x00你好💡"
	wantTime := time.Date(2026, 12, 3, 0, 0, 0, 123456000, time.UTC)
	var gotMoney int64
	var gotBytes []byte
	var gotText string
	var gotTime time.Time
	var nullable sql.NullString
	if err := conn.QueryRowContext(ctx, "SELECT ?, ?, ?, CAST(? AS DATETIME(6)), ?", int64(math.MaxInt64-1000), wantBytes, wantText, wantTime, nil).Scan(&gotMoney, &gotBytes, &gotText, &gotTime, &nullable); err != nil {
		t.Fatal(err)
	}
	if gotMoney != math.MaxInt64-1000 || !bytes.Equal(gotBytes, wantBytes) || gotText != wantText || !gotTime.Equal(wantTime) || nullable.Valid {
		t.Fatal("parameter values changed")
	}
	payload := []byte(`{"title":"你好?","amount":4200}`)
	var valid int
	var title string
	if err := conn.QueryRowContext(ctx, "SELECT JSON_VALID(?), JSON_UNQUOTE(JSON_EXTRACT(?, '$.title'))", string(payload), string(payload)).Scan(&valid, &title); err != nil || valid != 1 || title != "你好?" {
		t.Fatalf("UTF8 JSON text semantics changed: valid=%d title=%q error=%v", valid, title, err)
	}
	// Production binds JSON to a column before reading it, unlike a binary SQL expression.
	for _, connection := range []*sql.Conn{legacyConn, conn} {
		checkJSONColumn(ctx, t, connection, payload, wantTime)
	}
}

func checkJSONColumn(ctx context.Context, t *testing.T, connection *sql.Conn, payload []byte, wantTime time.Time) {
	t.Helper()
	tx, err := connection.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil {
			t.Error(err)
		}
	}()
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO dsp_published_config (tenant_id,aggregate_type,aggregate_id,aggregate_version,config_version,payload,updated_at) VALUES (?, 'parameter-test', ?, 1, 1, ?, ?)`, id, id, payload, wantTime); err != nil {
		t.Fatal(err)
	}
	var stored []byte
	var storedTitle string
	if err := tx.QueryRowContext(ctx, `SELECT payload, JSON_UNQUOTE(JSON_EXTRACT(payload,'$.title')) FROM dsp_published_config WHERE tenant_id=? AND aggregate_type='parameter-test' AND aggregate_id=?`, id, id).Scan(&stored, &storedTitle); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored, payload) || storedTitle != "你好?" {
		t.Fatal("JSON column assignment/read changed")
	}
}
