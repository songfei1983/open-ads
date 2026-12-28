package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/google/uuid"
	adapterHTTP "github.com/songfei1983/open-ads/dmp/internal/dmp/adapter/http"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/config"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/control"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/gate"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/internalapi"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/observability"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/retention"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/revocation"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/snapshot"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/valkey"
)

func main() {
	if !run() {
		os.Exit(1)
	}
}

func run() bool {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load configuration", slog.Any("error", err))
		return false
	}

	if len(os.Args) > 1 {
		if len(os.Args) != 2 || os.Args[1] != "--initialize-revocation-journal" || cfg.RevocationJournalDir == "" {
			slog.Error("invalid DMP command")
			return false
		}
		cfg.InitializeRevocationJournal = true
	}
	shutdownTracing, err := telemetry.Init(context.Background(), "open-ads-dmp")
	if err != nil {
		slog.Error("failed to initialize tracing", slog.Any("error", err))
		return false
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), telemetry.ShutdownTimeout)
		defer cancel()
		if err := shutdownTracing(ctx); err != nil {
			slog.Warn("shut down tracing", "error", err)
		}
	}()
	logger := observability.NewLogger(cfg.ServiceName, cfg.LogLevel)
	logger.Info("initializing DMP application",
		slog.String("environment", cfg.Environment),
		slog.Int("port", cfg.Port),
	)

	options, closeControl, err := controlPlaneOptions(cfg, logger)
	if err != nil {
		logger.Error("failed to initialize the DMP control plane", slog.Any("error", err))
		return false
	}
	defer closeControl()
	if cfg.InitializeRevocationJournal {
		logger.Info("independent revocation journal initialized")
		return true
	}

	return serve(adapterHTTP.NewServer(cfg, logger, options...), logger)
}

func serve(server *adapterHTTP.Server, logger *slog.Logger) bool {

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	defer signal.Stop(stop)
	failed := make(chan error, 1)
	go func() {
		if err := server.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	select {
	case err := <-failed:
		logger.Error("server fatal error", slog.Any("error", err))
		return false
	case sig := <-stop:
		logger.Info("shutdown signal received", slog.String("signal", sig.String()))
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", slog.Any("error", err))
		return false
	}

	logger.Info("DMP service stopped cleanly")
	return true
}

// controlPlaneOptions binds the management API to the configured tenant. When no
// admin token is configured the API stays disabled (503) instead of exposing
// unauthenticated writes.
func controlPlaneOptions(cfg *config.Config, logger *slog.Logger) ([]adapterHTTP.Option, func(), error) {
	if cfg.AdminToken == "" {
		logger.Warn("DMP management API is disabled; DMP_ADMIN_TOKEN is not configured")
	}
	if cfg.AdminToken == "" && cfg.InternalToken == "" {
		return nil, func() {}, nil
	}
	tenantID, err := uuid.Parse(cfg.AdminTenantID)
	if err != nil {
		return nil, func() {}, fmt.Errorf("parse DMP_ADMIN_TENANT_ID: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := control.OpenClickHouse(ctx, cfg.ClickHouseAddr, cfg.ClickHouseUser, cfg.ClickHousePassword, cfg.ClickHouseDatabase)
	if err != nil {
		if cfg.RevocationJournalDir != "" {
			return nil, func() {}, fmt.Errorf("journal recovery requires ClickHouse: %w", err)
		}
		logger.Warn("DMP definition stores unavailable; management and internal APIs answer 503",
			slog.String("clickhouse_addr", cfg.ClickHouseAddr), slog.Any("error", err))
		return nil, func() {}, nil
	}
	controlStore := control.NewClickHouseStore(conn, tenantID)
	snapshotStore := snapshot.NewStore(conn, controlStore, tenantID)
	revocationStore := revocation.NewStore(conn, tenantID)
	if cfg.InitializeRevocationJournal {
		err := revocationStore.InitializeJournal(ctx, cfg.RevocationJournalDir)
		closeControlResource(logger, "ClickHouse", conn.Close)
		return nil, func() {}, err
	}
	if cfg.RevocationJournalDir != "" {
		replayCtx, replayCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		replayErr := revocationStore.EnableJournal(replayCtx, cfg.RevocationJournalDir)
		replayCancel()
		if replayErr != nil {
			closeControlResource(logger, "ClickHouse", conn.Close)
			return nil, func() {}, replayErr
		}
	}

	return startServices(ctx, cfg, logger, tenantID, conn, controlStore, snapshotStore, revocationStore)
}

func startServices(ctx context.Context, cfg *config.Config, logger *slog.Logger, tenantID uuid.UUID, conn clickhouse.Conn, controlStore *control.ClickHouseStore, snapshotStore *snapshot.Store, revocationStore *revocation.Store) ([]adapterHTTP.Option, func(), error) {
	workerCtx, stopWorkers := context.WithCancel(context.WithoutCancel(ctx))
	var workers sync.WaitGroup
	if cfg.RevocationJournalDir != "" {
		workers.Go(func() { expireJournal(workerCtx, revocationStore, logger) })
	}
	loadTombstones := tombstoneLoader(revocationStore)
	var denyGate *gate.Gate
	businessMetrics := observability.NewDMPMetrics(nil)
	options := []adapterHTTP.Option{
		adapterHTTP.WithBusinessMetrics(businessMetrics),
		adapterHTTP.WithControlStore(controlStore),
		adapterHTTP.WithSnapshotStore(snapshotStore),
		adapterHTTP.WithRevocationStore(revocationStore),
		adapterHTTP.WithIdempotencyStore(internalapi.NewIdempotencyStore(conn, tenantID)),
	}
	if cfg.InternalToken != "" {
		gateClient := &valkey.Client{Address: cfg.ValkeyAddr, Username: cfg.ValkeyUser, Password: cfg.ValkeyPassword, Timeout: 2 * time.Second}
		denyGate = gate.New(gateClient, tenantID.String())
		epoch, gateErr := denyGate.Recover(ctx, loadTombstones)
		if gateErr != nil {
			logger.Warn("deny gate is not ready; audience lookups fail closed",
				slog.String("valkey_addr", cfg.ValkeyAddr), slog.Any("error", gateErr))
		} else {
			businessMetrics.GateEpoch(epoch)
			logger.Info("deny gate ready", slog.String("valkey_addr", cfg.ValkeyAddr), slog.Uint64("epoch", epoch))
		}
		options = append(options, adapterHTTP.WithDenyGate(denyGate))
	}

	retentionWorker := newRetentionWorker(cfg, logger, tenantID, snapshotStore, revocationStore)
	options = append(options, adapterHTTP.WithRetentionService(retentionWorker))
	workers.Go(func() { retentionWorker.Run(workerCtx, cfg.RetentionInterval) })

	options = append(options, readiness(conn, denyGate, loadTombstones, businessMetrics))
	return options, func() {
		stopWorkers()
		workers.Wait()
		closeControlResource(logger, "journal", revocationStore.CloseJournal)
		closeControlResource(logger, "control store", controlStore.Close)
	}, nil
}

func closeControlResource(logger *slog.Logger, name string, closeFn func() error) {
	if err := closeFn(); err != nil {
		logger.Warn("close DMP resource", "resource", name, "error", err)
	}
}

func expireJournal(workerCtx context.Context, revocationStore *revocation.Store, logger *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-workerCtx.Done():
			return
		case <-ticker.C:
			if err := revocationStore.ExpireJournal(); err != nil {
				logger.Error("revocation journal expiry failed", slog.Any("error", err))
			}
		}
	}

}

func tombstoneLoader(revocationStore *revocation.Store) func(context.Context) ([]gate.DenyEntry, error) {
	return func(loadCtx context.Context) ([]gate.DenyEntry, error) {
		tombstones, err := revocationStore.Tombstones(loadCtx)
		if err != nil {
			return nil, err
		}
		entries := make([]gate.DenyEntry, 0, len(tombstones))
		for _, tombstone := range tombstones {
			entries = append(entries, gate.DenyEntry{
				Namespace: tombstone.Namespace, Token: tombstone.Token, ReasonCode: tombstone.ReasonCode,
			})
		}
		return entries, nil
	}

}

func newRetentionWorker(cfg *config.Config, logger *slog.Logger, tenantID uuid.UUID, snapshotStore *snapshot.Store, revocationStore *revocation.Store) *retention.Worker {
	retentionWorker := retention.NewWorker(snapshotStore, revocationStore, retention.Policy{
		MembershipRetention: time.Duration(cfg.MembershipRetentionDays) * 24 * time.Hour,
		EventRetention:      time.Duration(cfg.EventRetentionDays) * 24 * time.Hour,
		PhysicalDeleteGrace: time.Duration(cfg.PhysicalDeleteGraceMins) * time.Minute,
		PhysicalDeleteSLA:   time.Duration(cfg.PhysicalDeleteSLADays) * 24 * time.Hour,
	}, logger)
	retentionLocker := &valkey.Client{Address: cfg.ValkeyAddr, Username: cfg.ValkeyUser, Password: cfg.ValkeyPassword, Timeout: 2 * time.Second}
	retentionWorker.WithLocker(retention.LockerValkey(retentionLocker), "dmp:"+tenantID.String()+":retention:lease")
	return retentionWorker
}

func readiness(conn clickhouse.Conn, denyGate *gate.Gate, loadTombstones func(context.Context) ([]gate.DenyEntry, error), businessMetrics *observability.DMPMetrics) adapterHTTP.Option {
	// Readiness fails while the store is unreachable and while the deny gate is
	// rebuilding, so traffic is never routed to an instance that could answer
	// with an unverified audience.
	return adapterHTTP.WithReadinessCheck(func(checkCtx context.Context) error {
		if err := conn.Ping(checkCtx); err != nil {
			return fmt.Errorf("clickhouse unreachable: %w", err)
		}
		if denyGate != nil {
			epoch, err := denyGate.Recover(checkCtx, loadTombstones)
			if err != nil {
				return fmt.Errorf("deny gate not ready: %w", err)
			}
			businessMetrics.GateEpoch(epoch)
		}
		return nil
	})

}
