package snapshot_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
)

// BenchmarkResolveQueryParallelism isolates the two fresh ClickHouse reads;
// it does not measure HTTP, the deny barrier, or the complete acceptance path.
func BenchmarkResolveQueryParallelism(b *testing.B) {
	store, defs, _ := newIntegrationStore(b)
	seedDefinitions(b, defs)
	hit, miss, latest := seedReadBenchmark(b, store)
	for _, threads := range []int{0, 1} {
		b.Run(fmt.Sprintf("max_threads_%d", threads), func(b *testing.B) {
			settings := clickhouse.Settings{"log_comment": fmt.Sprintf("resolve-read-benchmark-%d", threads)}
			if threads != 0 {
				settings["max_threads"] = threads
			}
			queryContext := clickhouse.Context(context.Background(), clickhouse.WithSettings(settings))
			runReadBenchmark(b, store, queryContext, hit, miss, latest)
		})
	}
}

func BenchmarkResolveConnectionCapacity(b *testing.B) {
	store, defs, tenant := newIntegrationStore(b)
	seedDefinitions(b, defs)
	hit, miss, latest := seedReadBenchmark(b, store)
	// Reference factory options differ only in the bounded open/idle capacity.
	conn, err := clickhouse.Open(&clickhouse.Options{
		Addr: []string{envOr("DMP_CLICKHOUSE_TEST_ADDR", "127.0.0.1:9000")},
		Auth: clickhouse.Auth{Database: envOr("DMP_CLICKHOUSE_TEST_DATABASE", "dmp"),
			Username: envOr("DMP_CLICKHOUSE_TEST_USER", "dmp_user"), Password: envOr("DMP_CLICKHOUSE_TEST_PASSWORD", "dmp_clickhouse_password")},
		DialTimeout: 5 * time.Second, MaxOpenConns: 8, MaxIdleConns: 8,
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { closeTestStore(b, conn.Close) })
	for _, variant := range []struct {
		capacity int
		store    *snapshot.Store
	}{{4, store}, {8, snapshot.NewStore(conn, defs, tenant)}} {
		b.Run(fmt.Sprintf("pool_%d", variant.capacity), func(b *testing.B) {
			queryContext := clickhouse.Context(context.Background(), clickhouse.WithSettings(clickhouse.Settings{
				"log_comment": fmt.Sprintf("resolve-pool-benchmark-%d", variant.capacity),
			}))
			runReadBenchmark(b, variant.store, queryContext, hit, miss, latest)
		})
	}
}

func seedReadBenchmark(b *testing.B, store *snapshot.Store) (hit, miss, latest string) {
	b.Helper()
	ctx := context.Background()
	hit, miss = "5555555555555555555555555555555555555555555555555555555555555555", "6666666666666666666666666666666666666666666666666666666666666666"
	for index := range 2 {
		job, err := store.CreateJob(ctx, snapshot.CreateJobInput{
			ProviderID: "dmp-provider-01", Namespace: "publisher-account-v1",
			SchemaVersion: 1, SourceVersion: fmt.Sprintf("read-benchmark-%d", index), ExpectedRows: 2,
		})
		if err != nil {
			b.Fatal(err)
		}
		_, err = store.AppendRows(ctx, job.SnapshotID, []snapshot.MemberRow{{
			SubjectToken: hit, SubjectKeyVersion: 1, SegmentIDs: []string{"seg-tech-enthusiasts", "seg-sports-fans"},
		}})
		if err != nil {
			b.Fatal(err)
		}
		if _, err := store.Verify(ctx, job.SnapshotID); err != nil {
			b.Fatal(err)
		}
		if _, err := store.Publish(ctx, job.SnapshotID); err != nil {
			b.Fatal(err)
		}
		latest = job.SnapshotID
	}
	return hit, miss, latest
}

func runReadBenchmark(b *testing.B, store *snapshot.Store, queryContext context.Context, hit, miss, latest string) {
	b.Helper()
	b.ReportAllocs()
	b.SetParallelism(2)
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		index := 0
		for pb.Next() {
			token, expected := hit, 2
			if index%2 == 1 {
				token, expected = miss, 0
			}
			index++
			result, err := store.Resolve(queryContext, snapshot.ResolveInput{
				Namespace: "publisher-account-v1", ProviderID: "dmp-provider-01", SubjectToken: token,
			})
			if err != nil || result.SnapshotID != latest || len(result.Segments) != expected {
				b.Errorf("resolve result mismatch: %v", err)
				return
			}
		}
	})
}
