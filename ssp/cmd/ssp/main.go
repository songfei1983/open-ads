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
	"github.com/songfei1983/open-ads/identity/securehttp"
	adapterHTTP "github.com/songfei1983/open-ads/ssp/internal/ssp/adapter/http"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/config"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/control"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/dmp"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/domain"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/ledger"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/netguard"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/noticeoutbox"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/observability"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/render"
	sspRuntime "github.com/songfei1983/open-ads/ssp/internal/ssp/runtime"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/snapshot"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/token"
	"github.com/songfei1983/open-ads/ssp/internal/ssp/valkey"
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

	shutdownTracing, err := telemetry.Init(context.Background(), "open-ads-ssp")
	if err != nil {
		slog.Error("failed to initialize tracing", slog.Any("error", err))
		return false
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), telemetry.ShutdownTimeout)
		defer cancel()
		if err := shutdownTracing(ctx); err != nil {
			slog.Warn("stop SSP tracing", "error", err)
		}
	}()
	logger := observability.NewLogger(cfg.ServiceName, cfg.LogLevel)
	logger.Info("initializing SSP application",
		slog.String("environment", cfg.Environment),
		slog.Int("port", cfg.Port),
	)

	server := adapterHTTP.NewServer(cfg, logger)
	var stopWorker context.CancelFunc

	if cfg.AdminTenantID != "" {
		db, err := openDatabase(cfg)
		if err != nil {
			logger.Error("failed to initialize SSP configuration database", slog.Any("error", err))
			return false
		}
		defer closeDatabase(db)
		stopWorker = startTenant(cfg, server, db, logger)
		if stopWorker == nil {
			return false
		}
	} else {
		logger.Warn("SSP config refresh is disabled; configure SSP_ADMIN_TENANT_ID")
		server.SetReady(true)
	}

	return serve(server, logger, stopWorker)
}

func refreshConfig(workerCtx context.Context, server *adapterHTTP.Server, store *control.SQLStore, client *valkey.Client, cfg *config.Config, instanceID string, logger *slog.Logger) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	writer := &sspRuntime.Writer{Client: client, Tenant: cfg.AdminTenantID}
	manifestKey := "ssp:manifest:{" + cfg.AdminTenantID + "}"
	publisher := cfg.ConfigPublisher || cfg.AdminToken != ""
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
			if _, err := store.PublishPending(ctx, client); err != nil {
				publishErr = err
			}
		}
		loadStart := time.Now()
		observedVersion, generatedAt, readErr := loadActiveManifest(ctx, client, manifestKey)
		localVersion := snapshot.CurrentVersion()
		synced := readErr == nil && localVersion == observedVersion && publishErr == nil
		heartbeat := sspRuntime.Heartbeat{
			InstanceID: instanceID, ManifestVersion: localVersion, ObservedVersion: observedVersion,
			Ready: synced, HeartbeatUnix: time.Now().UTC().Unix(),
		}
		if err := writer.Report(ctx, heartbeat); err != nil {
			if readErr == nil {
				readErr = err
			}
			synced = false
		}
		cancel()
		lastSuccess = updateReadiness(server, synced, readErr, lastSuccess, generatedAt, loadStart)
		if publishErr != nil {
			logger.Error("failed to publish SSP config outbox", slog.Any("error", publishErr))
		}
		if readErr != nil {
			logger.Warn("SSP instance has not synchronized its manifest", slog.Any("error", readErr))
		}
	}
}

func openDatabase(cfg *config.Config) (*sql.DB, error) {
	dbConfig := mysql.Config{
		User: cfg.DBUser, Passwd: cfg.DBPassword, Net: "tcp",
		Addr: net.JoinHostPort(cfg.DBHost, strconv.Itoa(cfg.DBPort)), DBName: cfg.DBName,
		ParseTime: true, Loc: time.UTC, AllowNativePasswords: true,
	}
	db, err := sql.Open("mysql", dbConfig.FormatDSN())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(16)
	db.SetMaxIdleConns(8)
	db.SetConnMaxLifetime(5 * time.Minute)
	db.SetConnMaxIdleTime(time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		closeDatabase(db)
		return nil, err
	}
	return db, nil
}

func closeDatabase(db *sql.DB) {
	if err := db.Close(); err != nil {
		slog.Warn("close SSP database", "error", err)
	}
}

func serve(server *adapterHTTP.Server, logger *slog.Logger, stopWorker context.CancelFunc) bool {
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
	if stopWorker != nil {
		stopWorker()
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed", slog.Any("error", err))
		return false
	}
	logger.Info("SSP service stopped cleanly")
	return true
}

func startTenant(cfg *config.Config, server *adapterHTTP.Server, db *sql.DB, logger *slog.Logger) context.CancelFunc {
	store, err := control.NewSQLStore(db, cfg.AdminTenantID)
	if err != nil {
		logger.Error("failed to initialize SSP management store", slog.Any("error", err))
		return nil
	}
	if err := store.EnsureTenant(context.Background(), "sandbox"); err != nil {
		logger.Error("failed to ensure SSP tenant", slog.Any("error", err))
		return nil
	}
	ledgerStore, err := ledger.NewStore(db, cfg.AdminTenantID)
	if err != nil {
		logger.Error("failed to initialize the SSP ledger", slog.Any("error", err))
		return nil
	}
	server.SetLedger(ledgerStore)
	noticeStore, err := noticeoutbox.NewStore(db, cfg.AdminTenantID)
	if err != nil {
		logger.Error("failed to initialize the SSP notice outbox", slog.Any("error", err))
		return nil
	}
	server.SetNoticeOutbox(noticeStore)
	noticeSender, billableOutbox := outboxSenders(cfg, server, logger, noticeStore, ledgerStore)
	valkeyClient := &valkey.Client{
		Address: cfg.ValkeyAddr, Username: cfg.ValkeyUser, Password: cfg.ValkeyPassword,
		TLS: cfg.ValkeyTLS, Timeout: 2 * time.Second,
	}
	server.SetSharedValkey(valkeyClient)

	if !configureDelivery(cfg, server, logger, ledgerStore) {
		return nil
	}
	configureAdmin(cfg, server, logger, ledgerStore, store, valkeyClient)
	instanceID, err := domain.NewUUIDv7()
	if err != nil {
		logger.Error("failed to create SSP instance incarnation", slog.Any("error", err))
		return nil
	}
	workerCtx, cancel := context.WithCancel(context.Background())

	go refreshConfig(workerCtx, server, store, valkeyClient, cfg, instanceID, logger)
	go billableOutbox.Run(workerCtx, time.Second)
	noticeDone := make(chan struct{})
	go func() {
		defer close(noticeDone)
		noticeSender.Run(workerCtx, time.Second)
	}()
	return func() {
		cancel()
		<-noticeDone
	}
}

func outboxSenders(cfg *config.Config, server *adapterHTTP.Server, logger *slog.Logger, noticeStore *noticeoutbox.Store, ledgerStore *ledger.Store) (*noticeoutbox.Sender, *ledger.Sender) {
	noticeSender := &noticeoutbox.Sender{
		Metrics:       server.Metrics(),
		Store:         noticeStore,
		Client:        server.NoticeHTTPClient(),
		Timeout:       server.NoticeTimeout(),
		Logger:        logger,
		SigningSecret: []byte(cfg.DSPCallbackSigningSecret),
	}
	billableOutbox := &ledger.Sender{
		Metrics:       server.Metrics(),
		Store:         ledgerStore,
		Logger:        logger,
		SigningSecret: []byte(cfg.DSPCallbackSigningSecret),
		Client: &http.Client{
			Timeout: 2 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: securehttp.HTTPSOnly(&http.Transport{TLSClientConfig: cfg.TLS.Client(),
				DialContext:         netguard.DialContext(2*time.Second, cfg.AllowPrivateCallbacks),
				MaxIdleConnsPerHost: 8,
				IdleConnTimeout:     30 * time.Second,
			}, cfg.TLS != nil),
		},
	}
	return noticeSender, billableOutbox
}

func configureDelivery(cfg *config.Config, server *adapterHTTP.Server, logger *slog.Logger, ledgerStore *ledger.Store) bool {
	var codec *token.Codec
	if cfg.TokenKey != "" {
		key, err := hex.DecodeString(cfg.TokenKey)
		if err != nil {
			logger.Error("failed to decode SSP token key", slog.Any("error", err))
			return false
		}
		codec, err = token.NewCodec(key, cfg.TokenKeyVersion)
		if err != nil {
			logger.Error("failed to create SSP token codec", slog.Any("error", err))
			return false
		}
		server.SetTokenCodec(codec)
		readStore, err := render.NewReadStore(cfg.AssetStoreRoot)
		if err != nil {
			logger.Error("failed to initialize the SSP creative asset store", slog.Any("error", err))
			return false
		}
		server.SetRenderer(&render.Renderer{Clicks: ledgerStore, Codec: codec, Store: readStore, TenantID: cfg.AdminTenantID, Metrics: server.Metrics()})
	} else {
		logger.Warn("SSP render tokens are disabled; configure SSP_TOKEN_KEY to serve filled ads")
	}

	if cfg.DMPURL != "" && cfg.SubjectHMACKey != "" {
		key, err := hex.DecodeString(cfg.SubjectHMACKey)
		if err != nil {
			logger.Error("failed to decode SSP subject HMAC key", slog.Any("error", err))
			return false
		}
		server.SetDMPAdapter(&dmp.Adapter{
			BaseURL: cfg.DMPURL, TenantID: cfg.DMPTenantID, Namespace: cfg.DMPNamespace,
			ProviderID: cfg.DMPProviderID, HMACKey: key, Timeout: cfg.DMPTimeout,
			Client: &http.Client{
				Timeout:       2 * time.Second,
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
				Transport:     &http.Transport{TLSClientConfig: cfg.TLS.Client(), DialContext: netguard.DialContext(2*time.Second, cfg.AllowPrivateCallbacks)},
			},
		})
	} else if cfg.DMPURL != "" {
		logger.Warn("SSP audience lookups are disabled; configure SSP_SUBJECT_HMAC_KEY")
	}

	return true
}

func configureAdmin(cfg *config.Config, server *adapterHTTP.Server, logger *slog.Logger, ledgerStore *ledger.Store, store *control.SQLStore, valkeyClient *valkey.Client) {
	if cfg.AdminToken != "" {
		runtimeReader := &sspRuntime.Reader{Client: valkeyClient, Tenant: cfg.AdminTenantID}
		adminMux := http.NewServeMux()
		ledgerAdmin := ledger.NewAdminHandler(ledgerStore, cfg.AdminToken, cfg.FinanceToken)
		// ServeMux matches a trailing-slash pattern as a subtree; the bare
		// pattern only matches the collection path itself.
		adminMux.Handle("/admin/v1/billable-outbox", ledgerAdmin)
		adminMux.Handle("/admin/v1/billable-outbox/", ledgerAdmin)
		adminMux.Handle("/admin/v1/publisher-payable", ledgerAdmin)
		adminMux.Handle("/admin/v1/publisher-payable/", ledgerAdmin)
		var adminOptions []control.AdminOption
		assetStore, assetErr := render.NewReadStore(cfg.AssetStoreRoot)
		if assetErr == nil {
			adminOptions = append(adminOptions, control.WithCreativeAssetUploader(assetStore, store.TenantID()))
		} else {
			logger.Warn("creative asset upload endpoint is disabled", slog.Any("error", assetErr))
		}
		adminMux.Handle("/", control.NewAdminHandler(store, cfg.AdminToken, runtimeReader, logger, adminOptions...))
		server.SetAdminHandler(adminMux)
		var partnerUploader control.CreativeAssetUploader
		if assetStore != nil {
			partnerUploader = assetStore
		}
		server.SetPartnerHandler(control.NewPartnerHandler(control.PartnerHandlerConfig{
			Store: store, Uploader: partnerUploader, TenantHex: store.TenantID(),
			SignatureTTL: cfg.RequestSignatureTTL, Logger: logger,
			LookupSecret: func(endpointID string) (string, bool) {
				endpoint, ok := lookupPartnerEndpoint(endpointID)
				return endpoint.SigningSecret, ok
			},
			LookupEndpoint: lookupPartnerEndpoint,
			Limiter:        server.RateLimiter(),
			ConsumeNonce:   server.ConsumePartnerNonce,
		}))
	} else {
		logger.Warn("SSP management API is disabled; SSP_ADMIN_TOKEN is not configured")
	}
	if cfg.InternalToken != "" {
		server.SetInternalHandler(control.NewInternalHandler(store, cfg.InternalToken, logger))
	} else {
		logger.Warn("SSP internal API is disabled; SSP_INTERNAL_TOKEN is not configured")
	}
}

func updateReadiness(server *adapterHTTP.Server, synced bool, readErr error, lastSuccess, generatedAt, loadStart time.Time) time.Time {
	if synced {
		lastSuccess = time.Now()
		staleness := time.Since(generatedAt)
		if staleness < 0 {
			staleness = 0
		}
		server.Metrics().ObserveSnapshotLoad(true, staleness)
		server.Metrics().ObserveSnapshotLoadDuration(time.Since(loadStart))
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
		return observedVersion, time.Time{}, fmt.Errorf("unsupported SSP manifest schema version %d", envelope.SchemaVersion)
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

func lookupPartnerEndpoint(endpointID string) (snapshot.DSPEndpoint, bool) {
	manifest, _, err := snapshot.Current()
	if err != nil || manifest == nil {
		return snapshot.DSPEndpoint{}, false
	}
	endpoint, ok := manifest.DSPEndpoints[endpointID]
	return endpoint, ok
}
