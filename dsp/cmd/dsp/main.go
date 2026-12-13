package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/songfei1983/open-ads/dsp/internal/dsp/decision"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/domain"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/lease"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/observability"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/snapshot"
	"github.com/songfei1983/open-ads/dsp/internal/dsp/valkey"
	"github.com/songfei1983/open-ads/pgstore"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("failed to load configuration", slog.Any("error", err))
		os.Exit(1)
	}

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
			os.Exit(1)
		}
		defer db.Close()
		server.Metrics().SetDatabaseStats(db.Stats)
		store, err = control.NewSQLStore(db, tenantID)
		if err != nil {
			logger.Error("failed to initialize DSP management store", slog.Any("error", err))
			os.Exit(1)
		}
		budgetStore, err = lease.NewSQLBudgetStore(db, tenantID)
		if err != nil {
			logger.Error("failed to initialize DSP settlement store", slog.Any("error", err))
			os.Exit(1)
		}
		if cfg.AdminToken != "" {
			assetStore, err := assets.NewFileStore(cfg.AssetStoreRoot)
			if err != nil {
				logger.Error("failed to initialize DSP asset store", slog.Any("error", err))
				os.Exit(1)
			}
			defer assetStore.Close()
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
		}
	}
	if tenantID != "" {
		if cfg.AdminToken == "" {
			logger.Warn("DSP management API is disabled; DSP_ADMIN_TOKEN is not configured")
		}
		instanceID, err := domain.NewUUIDv7()
		if err != nil {
			logger.Error("failed to create DSP instance incarnation", slog.Any("error", err))
			os.Exit(1)
		}
		valkeyClient := &valkey.Client{Address: cfg.ValkeyAddr, Username: cfg.ValkeyUser, Password: cfg.ValkeyPassword, TLS: cfg.ValkeyTLS, Timeout: 2 * time.Second}
		defer valkeyClient.Close()
		valkeyAllocator, err := lease.NewValkeyBudgetAllocator(valkeyClient, tenantID, instanceID)
		if err != nil {
			logger.Error("failed to create DSP Valkey budget allocator", slog.Any("error", err))
			os.Exit(1)
		}
		// Cross-instance budget coordination: leases live 30s and renew every
		// 5s; reservations stay settleable for 11 minutes after a bid.
		reserver, err := lease.NewValkeyReserver(valkeyAllocator, 30*time.Second, 11*time.Minute, 25*time.Millisecond, server.Metrics())
		if err != nil {
			logger.Error("failed to create DSP budget reserver", slog.Any("error", err))
			os.Exit(1)
		}
		var codec *lease.TokenCodec
		if cfg.LeaseTokenKey != "" {
			key, err := hex.DecodeString(cfg.LeaseTokenKey)
			if err != nil {
				logger.Error("failed to decode DSP lease token key", slog.Any("error", err))
				os.Exit(1)
			}
			codec, err = lease.NewTokenCodec(cfg.LeaseKeyVersion, key)
			if err != nil {
				logger.Error("failed to create DSP reservation token codec", slog.Any("error", err))
				os.Exit(1)
			}
			server.SetTokenCodec(codec)
		} else {
			logger.Warn("DSP reservation tokens are disabled; configure DSP_LEASE_TOKEN_KEY")
		}
		server.SetReserver(reserver)
		if budgetStore != nil {
			if cfg.SettlementCacheEpoch != "" {
				budgetStore.EnableSettlementCache(valkeyClient, cfg.SettlementCacheEpoch)
			}
			if cfg.IsolateWinPool {
				winDB, err := openPool(cfg, 4)
				if err != nil {
					logger.Error("failed to open win notice database", slog.Any("error", err))
					os.Exit(1)
				}
				defer winDB.Close()
				wins, err := lease.NewSQLBudgetStore(winDB, tenantID)
				if err != nil {
					logger.Error("failed to initialize win store", slog.Any("error", err))
					os.Exit(1)
				}
				server.SetSettlementStore(isolatedNotices{budgetStore, wins})
				server.Metrics().SetDatabaseStats(func() sql.DBStats { return combinedStats(db.Stats(), winDB.Stats()) })
				logger.Info("isolated win notice connections", "main", 12, "win", 4)
			} else {
				server.SetSettlementStore(budgetStore)
			}
		} else {
			logger.Warn("DSP settlement persistence is disabled; notices settle in Valkey only")
		}
		server.SetDecisioner(decision.FixtureDecisioner{
			Whitelist:     cfg.CreativeWhitelist,
			Reserver:      reserver,
			TokenCodec:    codec,
			BaseNoticeURL: cfg.BaseNoticeURL,
			TenantID:      tenantID,
		})
		workerCtx, cancel := context.WithCancel(context.Background())
		stopConfigWorker = cancel
		go refreshPublishedConfig(workerCtx, server, store, valkeyClient, tenantID, instanceID, cfg.ConfigPublisher || cfg.AdminToken != "", logger)
		if store != nil && budgetStore != nil {
			go superviseBudgetLeases(workerCtx, store, budgetStore, reserver, instanceID, logger)
		}
	} else {
		logger.Warn("DSP config refresh is disabled; configure DSP_ADMIN_TENANT_ID")
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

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
		os.Exit(1)
	}

	logger.Info("DSP service stopped cleanly")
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
		value, readErr := client.Do(ctx, "GET", manifestKey)
		observedVersion := ""
		var envelope struct {
			SchemaVersion int             `json:"schema_version"`
			Version       string          `json:"version"`
			GeneratedAt   time.Time       `json:"generated_at"`
			PayloadHash   string          `json:"payload_hash"`
			Manifest      json.RawMessage `json:"manifest"`
		}
		if readErr == nil {
			serialized, ok := value.(string)
			if !ok {
				readErr = fmt.Errorf("unexpected Valkey manifest response %T", value)
			} else if newline := strings.IndexByte(serialized, '\n'); newline < 0 {
				readErr = errors.New("invalid Valkey manifest envelope")
			} else {
				observedVersion = serialized[:newline]
				readErr = json.Unmarshal([]byte(serialized[newline+1:]), &envelope)
				if readErr == nil && envelope.SchemaVersion != 1 {
					readErr = fmt.Errorf("unsupported DSP manifest schema version %d", envelope.SchemaVersion)
				}
				if readErr == nil && (envelope.Version != observedVersion || len(envelope.Manifest) == 0 || envelope.GeneratedAt.IsZero()) {
					readErr = errors.New("Valkey manifest version does not match its payload")
				}
				if readErr == nil {
					digest := sha256.Sum256(envelope.Manifest)
					if hex.EncodeToString(digest[:]) != envelope.PayloadHash {
						readErr = errors.New("Valkey manifest payload hash mismatch")
					}
				}
				var manifest *snapshot.Manifest
				if readErr == nil {
					manifest = &snapshot.Manifest{}
					readErr = json.Unmarshal(envelope.Manifest, manifest)
				}
				if readErr == nil && manifest.Version != observedVersion {
					readErr = errors.New("manifest version does not match envelope version")
				}
				if readErr == nil && snapshot.CurrentVersion() != observedVersion {
					readErr = snapshot.Activate(manifest)
				}
			}
		} else if value == nil {
			readErr = errors.New("Valkey manifest is not available")
		}
		localVersion := snapshot.CurrentVersion()
		synced := readErr == nil && localVersion == observedVersion
		heartbeat := struct {
			InstanceID      string `json:"instance_id"`
			ManifestVersion string `json:"manifest_version"`
			ObservedVersion string `json:"observed_version"`
			Ready           bool   `json:"ready"`
			HeartbeatUnix   int64  `json:"heartbeat_unix"`
		}{instanceID, localVersion, observedVersion, synced && publishErr == nil, time.Now().UTC().Unix()}
		statusPayload, _ := json.Marshal(heartbeat)
		statusKey := "dsp:runtime:{" + tenantHex + "}:" + instanceID
		if _, err := client.Do(ctx, "SET", statusKey, string(statusPayload), "EX", "30"); err != nil {
			if readErr == nil {
				readErr = err
			}
			synced = false
		} else {
			indexKey := "dsp:runtime-index:{" + tenantHex + "}"
			now := strconv.FormatInt(time.Now().UTC().Unix(), 10)
			_, err := client.Do(ctx, "ZADD", indexKey, now, instanceID)
			if err == nil {
				cutoff := strconv.FormatInt(time.Now().UTC().Add(-30*time.Second).Unix(), 10)
				_, err = client.Do(ctx, "ZREMRANGEBYSCORE", indexKey, "-inf", cutoff)
			}
			if err != nil {
				if readErr == nil {
					readErr = err
				}
				synced = false
			}
		}
		cancel()
		if synced && publishErr == nil && readErr == nil {
			lastSuccess = time.Now()
			staleness := time.Since(envelope.GeneratedAt)
			if staleness < 0 {
				staleness = 0
			}
			// Record snapshot load duration and staleness metrics.
			loadDuration := time.Since(loadStart)
			server.Metrics().ObserveSnapshotLoadDuration(loadDuration)
			server.Metrics().ObserveSnapshotLoad(true, staleness)
			server.SetReady(true)
		} else {
			if readErr != nil {
				server.Metrics().ObserveSnapshotLoad(false, 0)
			}
			if !lastSuccess.IsZero() {
				server.Metrics().SetSnapshotStaleness(time.Since(lastSuccess))
			}
			if lastSuccess.IsZero() || time.Since(lastSuccess) > 10*time.Second {
				server.SetReady(false)
			}
		}
		if publishErr != nil {
			logger.Error("failed to publish DSP config outbox", slog.Any("error", publishErr))
		}
		if readErr != nil {
			logger.Warn("DSP instance has not synchronized its manifest", slog.Any("error", readErr))
		}
	}
}

func openDatabase(cfg *config.Config) (*sql.DB, error) {
	if cfg.IsolateWinPool {
		return openPool(cfg, 12)
	}
	return openPool(cfg, 16)
}

type isolatedNotices struct {
	adapterHTTP.SettlementStore
	adapterHTTP.WinNoticeRecorder
}

func combinedStats(a, b sql.DBStats) sql.DBStats {
	a.MaxOpenConnections += b.MaxOpenConnections
	a.OpenConnections += b.OpenConnections
	a.InUse += b.InUse
	a.Idle += b.Idle
	a.WaitCount += b.WaitCount
	a.WaitDuration += b.WaitDuration
	a.MaxIdleClosed += b.MaxIdleClosed
	a.MaxIdleTimeClosed += b.MaxIdleTimeClosed
	a.MaxLifetimeClosed += b.MaxLifetimeClosed
	return a
}

func openPool(cfg *config.Config, limit int) (*sql.DB, error) {
	var db *sql.DB
	var err error
	switch os.Getenv("OPENADS_EXPERIMENT_DB") {
	case "postgres":
		db, err = pgstore.Open(cfg.DBHost, cfg.DBPort, cfg.DBName, cfg.DBUser, cfg.DBPassword)
	case "", "mysql":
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
			Collation:         "utf8mb4_general_ci",
			// MariaDB uses the native password plugin; ensure the driver uses it.
			AllowNativePasswords: true,
		}
		dsn := dbConfig.FormatDSN()
		db, err = sql.Open("mysql", dsn)
	default:
		return nil, fmt.Errorf("unknown experiment database")
	}
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(limit)
	// Retain the bounded pool across notification bursts instead of redialing.
	db.SetMaxIdleConns(limit)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetConnMaxIdleTime(time.Minute)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}
