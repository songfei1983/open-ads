package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/songfei1983/open-ads/identity/telemetry"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"
	adapterHTTP "github.com/songfei1983/open-ads/dsp/internal/dsp/adapter/http"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/assets"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/config"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/control"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/conversion"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/observability"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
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

	shutdownTracing, err := telemetry.Init(context.Background(), "open-ads-dsp")
	if err != nil {
		slog.Error("failed to initialize tracing", slog.Any("error", err))
		return false
	}
	defer stopTracing(shutdownTracing)
	logger := observability.NewLogger(cfg.ServiceName, cfg.LogLevel)
	logger.Info("initializing DSP application",
		slog.String("environment", cfg.Environment),
		slog.Int("port", cfg.Port),
	)

	server := adapterHTTP.NewServer(cfg, logger)
	server.SetDecisioner(decision.NoBidDecisioner{})
	var stopConfigWorker context.CancelFunc
	tenantID := strings.ToLower(strings.ReplaceAll(cfg.AdminTenantID, "-", ""))
	var store *control.SQLStore
	var budgetStore *lease.SQLBudgetStore
	var db *sql.DB
	if cfg.AdminToken != "" || cfg.ConfigPublisher {
		db, err = openDatabase(cfg)
		if err != nil {
			logger.Error("failed to initialize DSP configuration database", slog.Any("error", err))
			return false
		}
		defer closeService(db)
		var files *assets.FileStore
		store, budgetStore, files = configureStores(cfg, server, db, tenantID, logger)
		if files != nil {
			defer closeService(files)
		}
		if store == nil || budgetStore == nil {
			return false
		}
	}
	if tenantID != "" {
		var client *valkey.Client
		client, stopConfigWorker = startTenant(cfg, server, store, budgetStore, tenantID, logger)
		if client != nil {
			defer closeService(client)
		}
		if stopConfigWorker == nil {
			return false
		}
	} else {
		logger.Warn("DSP config refresh is disabled; configure DSP_ADMIN_TENANT_ID")
	}

	return serve(server, logger, stopConfigWorker)
}

func refreshPublishedConfig(workerCtx context.Context, server *adapterHTTP.Server, store *control.SQLStore, client *valkey.Client, tenantID, instanceID string, publisher bool, logger *slog.Logger) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var lastSuccess time.Time
	for {
		select {
		case <-workerCtx.Done():
			return
		case <-ticker.C:
		}
		ctx, cancel := context.WithTimeout(workerCtx, 2*time.Second)
		var publishErr error
		if publisher {
			if store == nil {
				publishErr = errors.New("DSP config publisher has no database store")
			} else if _, err := store.PublishPending(ctx, client); err != nil {
				publishErr = err
			}
		}
		tenantHex := strings.ToLower(strings.ReplaceAll(tenantID, "-", ""))
		manifestKey := "dsp:manifest:{" + tenantHex + "}"
		// Measure the time spent loading the snapshot from Valkey and activating it.
		loadStart := time.Now()
		observedVersion, generatedAt, readErr := loadActiveManifest(ctx, client, manifestKey)
		localVersion := snapshot.CurrentVersion()
		synced := readErr == nil && localVersion == observedVersion
		if err := sendHeartbeat(ctx, client, tenantHex, instanceID, localVersion, observedVersion, synced && publishErr == nil); err != nil {
			if readErr == nil {
				readErr = err
			}
			synced = false
		}
		cancel()
		lastSuccess = updateReadiness(server, synced && publishErr == nil && readErr == nil, readErr, lastSuccess, generatedAt, loadStart)
		if publishErr != nil {
			logger.Error("failed to publish DSP config outbox", slog.Any("error", publishErr))
		}
		if readErr != nil {
			logger.Warn("DSP instance has not synchronized its manifest", slog.Any("error", readErr))
		}
	}
}

func openDatabase(cfg *config.Config) (*sql.DB, error) {
	dbConfig := mysql.Config{
		User:      cfg.DBUser,
		Passwd:    cfg.DBPassword,
		Net:       "tcp",
		Addr:      net.JoinHostPort(cfg.DBHost, strconv.Itoa(cfg.DBPort)),
		DBName:    cfg.DBName,
		ParseTime: true,
		Loc:       time.UTC,
		// Avoid prepare/execute/close for each statement while holding budget locks.
		InterpolateParams: true,
		// MariaDB uses the native password plugin; ensure the driver uses it.
		AllowNativePasswords: true,
	}
	// Set both values so each new session runs SET NAMES with an explicit collation.
	if err := dbConfig.Apply(mysql.Charset("utf8mb4", "utf8mb4_general_ci")); err != nil {
		return nil, fmt.Errorf("configure DSP database charset: %w", err)
	}
	dsn := dbConfig.FormatDSN()
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(16)
	// Retain the bounded pool across notification bursts instead of redialing.
	db.SetMaxIdleConns(16)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetConnMaxIdleTime(time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		closeService(db)
		return nil, err
	}
	return db, nil
}

func closeService(c io.Closer) {
	if err := c.Close(); err != nil {
		slog.Warn("close DSP resource", "error", err)
	}
}

func serve(server *adapterHTTP.Server, logger *slog.Logger, stopConfigWorker context.CancelFunc) bool {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(stop)

	go func() {
		if err := server.Start(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server fatal error", slog.Any("error", err))
			os.Exit(1)
		}
	}()

	sig := <-stop
	logger.Info("shutdown signal received", slog.String("signal", sig.String()))
	if stopConfigWorker != nil {
		stopConfigWorker()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", slog.Any("error", err))
		return false
	}

	logger.Info("DSP service stopped cleanly")
	return true
}

func configureStores(cfg *config.Config, server *adapterHTTP.Server, db *sql.DB, tenantID string, logger *slog.Logger) (*control.SQLStore, *lease.SQLBudgetStore, *assets.FileStore) {
	server.Metrics().SetDatabaseStats(db.Stats)
	if key, adv := os.Getenv("DSP_CONVERSION_SECRET_HEX"), os.Getenv("DSP_CONVERSION_ADVERTISER_ID"); key != "" || adv != "" {
		handler, err := conversion.New(db, tenantID, adv, key)
		if err != nil {
			logger.Error("invalid advertiser conversion configuration")
			return nil, nil, nil
		}
		server.SetConversionHandler(handler)
	}
	store, err := control.NewSQLStore(db, tenantID)
	if err != nil {
		logger.Error("failed to initialize DSP management store", slog.Any("error", err))
		return nil, nil, nil
	}
	budgetStore, err := lease.NewSQLBudgetStore(db, tenantID)
	if err != nil {
		logger.Error("failed to initialize DSP settlement store", slog.Any("error", err))
		return nil, nil, nil
	}
	budgetStore.SettlementMetrics = &server.Metrics().Settlements
	if cfg.AdminToken != "" {
		assetStore, err := assets.NewFileStore(cfg.AssetStoreRoot)
		if err != nil {
			logger.Error("failed to initialize DSP asset store", slog.Any("error", err))
			return nil, nil, nil
		}

		store.SetAssetStore(assetStore)
		server.SetAssetStore(assetStore)
		adminMux := http.NewServeMux()
		spendLedgerAdmin := lease.NewAdminHandler(budgetStore, cfg.AdminToken, cfg.FinanceToken)
		adminMux.Handle("/admin/v1/spend-ledger", spendLedgerAdmin)
		adminMux.Handle("/admin/v1/spend-ledger/", spendLedgerAdmin)
		adminMux.Handle("/", control.NewHandler(store, cfg.AdminToken, control.SSPSyncConfig{
			Client:  &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: cfg.TLS.Client()}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
			BaseURL: cfg.SSPInternalURL, Token: cfg.SSPInternalToken, EndpointID: cfg.SSPEndpointID,
		}))
		server.SetAdminHandler(adminMux)
		return store, budgetStore, assetStore
	}
	return store, budgetStore, nil
}

func startTenant(cfg *config.Config, server *adapterHTTP.Server, store *control.SQLStore, budgetStore *lease.SQLBudgetStore, tenantID string, logger *slog.Logger) (*valkey.Client, context.CancelFunc) {
	if cfg.AdminToken == "" {
		logger.Warn("DSP management API is disabled; DSP_ADMIN_TOKEN is not configured")
	}
	instanceID, err := domain.NewUUIDv7()
	if err != nil {
		logger.Error("failed to create DSP instance incarnation", slog.Any("error", err))
		return nil, nil
	}
	valkeyClient := &valkey.Client{ObserveStage: server.Metrics().ObserveValkeyStage, Address: cfg.ValkeyAddr, Username: cfg.ValkeyUser, Password: cfg.ValkeyPassword, TLS: cfg.ValkeyTLS, Timeout: 2 * time.Second}

	valkeyAllocator, err := lease.NewValkeyBudgetAllocator(valkeyClient, tenantID, instanceID)
	if err != nil {
		logger.Error("failed to create DSP Valkey budget allocator", slog.Any("error", err))
		return valkeyClient, nil
	}
	// Cross-instance budget coordination: leases live 30s and renew every
	// 5s; reservations stay settleable for 11 minutes after a bid.
	reserver, err := lease.NewValkeyReserver(valkeyAllocator, 30*time.Second, 11*time.Minute, lease.BidReserveTimeout, server.Metrics())
	if err != nil {
		logger.Error("failed to create DSP budget reserver", slog.Any("error", err))
		return valkeyClient, nil
	}
	codec, ok := configureToken(cfg, server, logger)
	if !ok {
		return valkeyClient, nil
	}
	server.SetReserver(reserver)
	if budgetStore != nil {
		if cfg.SettlementCacheEpoch != "" {
			budgetStore.EnableSettlementCache(valkeyClient, cfg.SettlementCacheEpoch)
		}
		server.SetSettlementStore(budgetStore)
	} else {
		logger.Warn("DSP settlement persistence is disabled; notices settle in Valkey only")
	}
	server.SetDecisioner(decision.FixtureDecisioner{
		Videos:         store,
		BudgetFallback: cfg.BudgetFallback,
		Whitelist:      cfg.CreativeWhitelist,
		Reserver:       reserver,
		TokenCodec:     codec,
		BaseNoticeURL:  cfg.BaseNoticeURL,
		TenantID:       tenantID,
	})
	workerCtx, cancel := context.WithCancel(context.Background())

	go refreshPublishedConfig(workerCtx, server, store, valkeyClient, tenantID, instanceID, cfg.ConfigPublisher || cfg.AdminToken != "", logger)
	if store != nil && budgetStore != nil {
		go superviseBudgetLeases(workerCtx, store, budgetStore, reserver, instanceID, logger, cfg.Environment == "development")
	}
	return valkeyClient, cancel
}

func configureToken(cfg *config.Config, server *adapterHTTP.Server, logger *slog.Logger) (*lease.TokenCodec, bool) {
	var codec *lease.TokenCodec
	if cfg.LeaseTokenKey != "" {
		key, err := hex.DecodeString(cfg.LeaseTokenKey)
		if err != nil {
			logger.Error("failed to decode DSP lease token key", slog.Any("error", err))
			return nil, false
		}
		codec, err = lease.NewTokenCodec(cfg.LeaseKeyVersion, key)
		if err != nil {
			logger.Error("failed to create DSP reservation token codec", slog.Any("error", err))
			return nil, false
		}
		server.SetTokenCodec(codec)
	} else {
		logger.Warn("DSP reservation tokens are disabled; configure DSP_LEASE_TOKEN_KEY")
	}
	return codec, true
}

func updateReadiness(server *adapterHTTP.Server, ready bool, readErr error, lastSuccess, generatedAt, loadStart time.Time) time.Time {
	if ready {
		lastSuccess = time.Now()
		staleness := time.Since(generatedAt)
		if staleness < 0 {
			staleness = 0
		}
		// Record snapshot load duration and staleness metrics.
		loadDuration := time.Since(loadStart)
		server.Metrics().ObserveSnapshotLoadDuration(loadDuration)
		server.Metrics().ObserveSnapshotLoad(true, staleness)
		server.SetReady(true)
		return lastSuccess
	}
	if readErr != nil {
		server.Metrics().ObserveSnapshotLoad(false, 0)
	}
	if !lastSuccess.IsZero() {
		server.Metrics().SetSnapshotStaleness(time.Since(lastSuccess))
	}
	if lastSuccess.IsZero() || time.Since(lastSuccess) > 10*time.Second {
		server.SetReady(false)
	}
	return lastSuccess
}

func sendHeartbeat(ctx context.Context, client *valkey.Client, tenantHex, instanceID, localVersion, observedVersion string, ready bool) error {
	heartbeat := struct {
		InstanceID      string `json:"instance_id"`
		ManifestVersion string `json:"manifest_version"`
		ObservedVersion string `json:"observed_version"`
		Ready           bool   `json:"ready"`
		HeartbeatUnix   int64  `json:"heartbeat_unix"`
	}{instanceID, localVersion, observedVersion, ready, time.Now().UTC().Unix()}

	statusPayload, err := json.Marshal(heartbeat)
	if err != nil {
		return err
	}
	statusKey := "dsp:runtime:{" + tenantHex + "}:" + instanceID
	if _, err := client.Do(ctx, "SET", statusKey, string(statusPayload), "EX", "30"); err != nil {
		return err
	}
	indexKey := "dsp:runtime-index:{" + tenantHex + "}"
	now := strconv.FormatInt(time.Now().UTC().Unix(), 10)
	if _, err := client.Do(ctx, "ZADD", indexKey, now, instanceID); err != nil {
		return err
	}
	cutoff := strconv.FormatInt(time.Now().UTC().Add(-30*time.Second).Unix(), 10)
	_, err = client.Do(ctx, "ZREMRANGEBYSCORE", indexKey, "-inf", cutoff)
	return err
}

func loadActiveManifest(ctx context.Context, client *valkey.Client, key string) (string, time.Time, error) {
	value, readErr := client.Do(ctx, "GET", key)

	var envelope struct {
		SchemaVersion int             `json:"schema_version"`
		Version       string          `json:"version"`
		GeneratedAt   time.Time       `json:"generated_at"`
		PayloadHash   string          `json:"payload_hash"`
		Manifest      json.RawMessage `json:"manifest"`
	}

	if readErr != nil {
		if value == nil {
			readErr = errors.New("valkey manifest is not available")
		}
		return "", time.Time{}, readErr
	}
	serialized, ok := value.(string)
	if !ok {
		return "", time.Time{}, fmt.Errorf("unexpected Valkey manifest response %T", value)
	}
	observedVersion, payload, found := strings.Cut(serialized, "\n")
	if !found {
		return "", time.Time{}, errors.New("invalid Valkey manifest envelope")
	}
	if err := json.Unmarshal([]byte(payload), &envelope); err != nil {
		return observedVersion, time.Time{}, err
	}
	if envelope.SchemaVersion != 1 {
		return observedVersion, time.Time{}, fmt.Errorf("unsupported DSP manifest schema version %d", envelope.SchemaVersion)
	}
	if envelope.Version != observedVersion || len(envelope.Manifest) == 0 || envelope.GeneratedAt.IsZero() {
		return observedVersion, time.Time{}, errors.New("valkey manifest version does not match its payload")
	}
	digest := sha256.Sum256(envelope.Manifest)
	if hex.EncodeToString(digest[:]) != envelope.PayloadHash {
		return observedVersion, time.Time{}, errors.New("valkey manifest payload hash mismatch")
	}
	manifest := &snapshot.Manifest{}
	if err := json.Unmarshal(envelope.Manifest, manifest); err != nil {
		return observedVersion, time.Time{}, err
	}
	if manifest.Version != observedVersion {
		return observedVersion, time.Time{}, errors.New("manifest version does not match envelope version")
	}
	if snapshot.CurrentVersion() != observedVersion {
		readErr = snapshot.Activate(manifest)
	}
	return observedVersion, envelope.GeneratedAt, readErr
}

func stopTracing(shutdownTracing func(context.Context) error) {
	ctx, cancel := context.WithTimeout(context.Background(), telemetry.ShutdownTimeout)
	defer cancel()
	if err := shutdownTracing(ctx); err != nil {
		slog.Warn("stop DSP tracing", "error", err)
	}
}
