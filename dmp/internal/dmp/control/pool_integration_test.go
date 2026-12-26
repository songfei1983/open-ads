//go:build integration

package control_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/control"
)

func TestClickHousePoolRetainsBurstCapacity(t *testing.T) {
	addr := os.Getenv("DMP_CLICKHOUSE_TEST_ADDR")
	if addr == "" {
		t.Skip("DMP_CLICKHOUSE_TEST_ADDR is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := control.OpenClickHouse(ctx, addr, envOr("DMP_CLICKHOUSE_TEST_USER", "dmp_user"), envOr("DMP_CLICKHOUSE_TEST_PASSWORD", "dmp_clickhouse_password"), envOr("DMP_CLICKHOUSE_TEST_DATABASE", "dmp"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	}()
	capacity := conn.Stats().MaxOpenConns
	if capacity < 2 {
		t.Fatal("pool needs concurrent capacity")
	}
	for round := 0; round < 2; round++ {
		start := make(chan struct{})
		results := make(chan error, capacity)
		for i := 0; i < capacity; i++ {
			go func() { <-start; var value uint8; results <- conn.QueryRow(ctx, "SELECT sleep(0.05)").Scan(&value) }()
		}
		close(start)
		for i := 0; i < capacity; i++ {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		deadline := time.Now().Add(time.Second)
		for conn.Stats().Idle < capacity && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if got := conn.Stats().Idle; got != capacity {
			t.Fatalf("burst %d retained %d of %d connections; later bursts would need redials", round, got, capacity)
		}
	}
}
