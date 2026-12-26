package snapshot_test

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
)

// BenchmarkResolve300QPSCapacity measures store latency at a fixed offered load.
// Run with -benchtime=6000x in an isolated synthetic database, never production.
// Dispatch is a store call, not proof of HTTP/socket writes or release acceptance.
func BenchmarkResolve300QPSCapacity(b *testing.B) {
	_, defs, tenant := newIntegrationStore(b)
	seedDefinitions(b, defs)
	for _, capacity := range []int{4, 8} {
		b.Run(fmt.Sprintf("pool_%d", capacity), func(b *testing.B) {
			conn, err := clickhouse.Open(&clickhouse.Options{
				Addr: []string{envOr("DMP_CLICKHOUSE_TEST_ADDR", "127.0.0.1:9000")},
				Auth: clickhouse.Auth{Database: envOr("DMP_CLICKHOUSE_TEST_DATABASE", "dmp"),
					Username: envOr("DMP_CLICKHOUSE_TEST_USER", "dmp_user"), Password: envOr("DMP_CLICKHOUSE_TEST_PASSWORD", "dmp_clickhouse_password")},
				DialTimeout: 5 * time.Second, MaxOpenConns: capacity, MaxIdleConns: capacity,
			})
			if err != nil {
				b.Fatal(err)
			}
			defer closeTestStore(b, conn.Close)
			store := snapshot.NewStore(conn, defs, tenant)
			_, miss, latest := seedReadBenchmark(b, store)
			ctx := clickhouse.Context(context.Background(), clickhouse.WithSettings(clickhouse.Settings{
				"log_comment": fmt.Sprintf("resolve-paced-pool-%d", capacity),
			}))
			measurePacedResolve(ctx, b, store, miss, latest)
		})
	}
}

func measurePacedResolve(ctx context.Context, b *testing.B, store *snapshot.Store, miss, latest string) {
	latencies := make([]time.Duration, b.N)
	var workers sync.WaitGroup
	var dispatched atomic.Int64
	failures := make(chan error, 1)
	slots := make(chan struct{}, 512)
	b.ResetTimer()
	start := time.Now()
	end := start.Add(time.Duration(b.N) * time.Second / 300)
	for index := range b.N {
		// Match the HTTP sender's three requests per 10ms batch.
		time.Sleep(time.Until(start.Add(time.Duration(index/3) * 10 * time.Millisecond)))
		slots <- struct{}{}
		workers.Go(func() {
			defer func() { <-slots }()
			began := time.Now()
			if began.Before(end) {
				dispatched.Add(1)
			}
			request, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			answer, err := store.Resolve(request, snapshot.ResolveInput{
				Namespace: "publisher-account-v1", ProviderID: "dmp-provider-01", SubjectToken: miss,
			})
			latencies[index] = time.Since(began)
			if err != nil || answer.SnapshotID != latest || len(answer.Segments) != 0 {
				select {
				case failures <- resolveMismatch(err):
				default:
				}
			}
		})
	}
	workers.Wait()
	b.StopTimer()
	select {
	case err := <-failures:
		b.Fatal(err)
	default:
	}
	if b.N == 6000 && dispatched.Load() != 6000 {
		b.Fatalf("dispatched %d/6000 store calls inside window", dispatched.Load())
	}
	slices.Sort(latencies)
	b.ReportMetric(float64(latencies[(95*b.N+99)/100-1])/float64(time.Millisecond), "p95-ms")
	b.ReportMetric(float64(latencies[(99*b.N+99)/100-1])/float64(time.Millisecond), "p99-ms")
	b.ReportMetric(float64(dispatched.Load()), "dispatched")
}
func resolveMismatch(err error) error {
	if err != nil {
		return fmt.Errorf("paced resolve mismatch: %w", err)
	}
	return fmt.Errorf("paced resolve mismatch: unexpected snapshot or segments")
}
