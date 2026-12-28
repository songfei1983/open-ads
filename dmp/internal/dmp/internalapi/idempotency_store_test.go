package internalapi_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/google/uuid"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/control"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/internalapi"
)

func integrationIdempotencyConn(t *testing.T) clickhouse.Conn {
	t.Helper()
	addr := os.Getenv("DMP_CLICKHOUSE_TEST_ADDR")
	if addr == "" {
		t.Skip("DMP_CLICKHOUSE_TEST_ADDR is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := control.OpenClickHouse(ctx, addr,
		testEnvOr("DMP_CLICKHOUSE_TEST_USER", "dmp_user"),
		testEnvOr("DMP_CLICKHOUSE_TEST_PASSWORD", "dmp_clickhouse_password"),
		testEnvOr("DMP_CLICKHOUSE_TEST_DATABASE", "dmp"))
	if err != nil {
		t.Fatalf("open clickhouse: %v", err)
	}
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})

	return conn
}

// Clone the deployed schema so forcing TTL cleanup never affects other tests.
func TestIdempotencyRetention(t *testing.T) {
	conn := integrationIdempotencyConn(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	table := "test_idempotency_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if err := conn.Exec(ctx, "CREATE TABLE "+table+" AS dmp_idempotency"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		if err := conn.Exec(cleanup, "DROP TABLE "+table+" SYNC"); err != nil {
			t.Error(err)
		}
	})

	// DateTime64 records can arrive one millisecond before a new second.
	// The part's expiration second must still cover all seven days.
	if err := conn.Exec(ctx, "INSERT INTO "+table+` (idempotency_key, recorded_at)
		SELECT 'fresh', toDateTime64(now(), 3) + INTERVAL 999 MILLISECOND`); err != nil {
		t.Fatal(err)
	}
	var seconds int64
	if err := conn.QueryRow(ctx, `SELECT toInt64(toUnixTimestamp(delete_ttl_info_max)) -
		(SELECT toUnixTimestamp(recorded_at) FROM `+table+`)
		FROM system.parts WHERE active AND database = currentDatabase() AND table = ?`, table).Scan(&seconds); err != nil {
		t.Fatal(err)
	}
	if seconds != 7*24*60*60+1 {
		t.Errorf("expiration offset = %d seconds, want 604801", seconds)
	}

	if err := conn.Exec(ctx, "INSERT INTO "+table+` (idempotency_key, recorded_at)
		SELECT 'over-day', now() - INTERVAL 25 HOUR
		UNION ALL SELECT 'near-week', now() - INTERVAL 167 HOUR
		UNION ALL SELECT 'expired', now() - INTERVAL 8 DAY`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Exec(ctx, "ALTER TABLE "+table+" MATERIALIZE TTL SETTINGS mutations_sync = 2"); err != nil {
		t.Fatal(err)
	}
	var keys string
	if err := conn.QueryRow(ctx, "SELECT arrayStringConcat(arraySort(groupArray(idempotency_key)), ',') FROM "+table).Scan(&keys); err != nil {
		t.Fatal(err)
	}
	if keys != "fresh,near-week,over-day" {
		t.Errorf("unexpected surviving keys: %s", keys)
	}
}

// TestIdempotencyStoreRoundTrips exercises the ClickHouse-backed store used in
// production; it is skipped without a reachable ClickHouse.
func TestIdempotencyStoreRoundTrips(t *testing.T) {
	conn := integrationIdempotencyConn(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	store := internalapi.NewIdempotencyStore(conn, uuid.New())
	key := "test-key-" + uuid.NewString()

	if _, found, err := store.Lookup(ctx, key, "snapshots:create"); err != nil || found {
		t.Fatalf("an unused key must not be found: found=%v err=%v", found, err)
	}

	record := internalapi.IdempotencyRecord{
		Key: key, Route: "snapshots:create", RequestHash: "hash-1",
		Status: 201, Body: `{"snapshot_id":"01a17d00-0000-7000-8000-000000000001"}`,
	}
	if err := store.Save(ctx, record); err != nil {
		t.Fatalf("save: %v", err)
	}

	stored, found, err := store.Lookup(ctx, key, "snapshots:create")
	if err != nil || !found {
		t.Fatalf("stored key must be found: found=%v err=%v", found, err)
	}
	if stored.Status != 201 || stored.RequestHash != "hash-1" || stored.Body != record.Body {
		t.Fatalf("stored record lost data: %+v", stored)
	}
	if stored.RecordedAt.IsZero() {
		t.Fatal("stored record is missing its timestamp")
	}

	// Keys are scoped per route: the same key on another route is unknown.
	if _, found, err := store.Lookup(ctx, key, "identity:revoke"); err != nil || found {
		t.Fatalf("keys must not leak across routes: found=%v err=%v", found, err)
	}
}

func testEnvOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
