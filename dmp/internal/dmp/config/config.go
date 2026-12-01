package config

import (
	"encoding/json"
	"fmt"
	"github.com/songfei1983/open-ads/dmp/internal/dmp/authn"
	"github.com/songfei1983/open-ads/identity/securehttp"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/songfei1983/open-ads/dmp/internal/dmp/domain"
)

// Config holds runtime configuration for the DMP service.
type Config struct {
	MTLSIdentities              map[string]authn.Identity
	RevocationJournalDir        string
	InitializeRevocationJournal bool
	TLS                         *securehttp.Config
	ServiceName                 string
	Environment                 string
	ConfigVersion               string
	Port                        int

	// ClickHouse configuration
	ClickHouseAddr     string
	ClickHouseUser     string
	ClickHousePassword string
	ClickHouseDatabase string
	RequestTimeout     time.Duration

	// Valkey Deny Gate configuration
	ValkeyAddr     string
	ValkeyUser     string
	ValkeyPassword string

	// Control plane (management API) configuration
	AdminToken    string
	AdminTenantID string
	AdminActor    string

	// Internal API token for trusted adapters (snapshot import, publication, revocation)
	InternalToken string

	// Retention policy (approved ceilings are enforced at load time)
	MembershipRetentionDays int
	EventRetentionDays      int
	PhysicalDeleteGraceMins int
	PhysicalDeleteSLADays   int
	RetentionInterval       time.Duration

	// Observability
	LogLevel string
}

// Load loads configuration from environment variables with sensible defaults.
func Load() (*Config, error) {
	workloadTLS, err := securehttp.Load(true)
	if err != nil {
		return nil, err
	}
	port, err := getEnvInt("DMP_PORT", 8082)
	if err != nil {
		return nil, err
	}
	requestTimeout, err := getEnvInt("DMP_REQUEST_TIMEOUT_MS", 15)
	if err != nil {
		return nil, err
	}
	retentionDays, err := getEnvInt("DMP_MEMBERSHIP_RETENTION_DAYS", 90)
	if err != nil {
		return nil, err
	}
	eventRetentionDays, err := getEnvInt("DMP_EVENT_RETENTION_DAYS", 365)
	if err != nil {
		return nil, err
	}
	graceMins, err := getEnvInt("DMP_PHYSICAL_DELETE_GRACE_MINUTES", 5)
	if err != nil {
		return nil, err
	}
	slaDays, err := getEnvInt("DMP_PHYSICAL_DELETE_SLA_DAYS", 30)
	if err != nil {
		return nil, err
	}
	retentionIntervalMins, err := getEnvInt("DMP_RETENTION_INTERVAL_MINUTES", 15)
	if err != nil {
		return nil, err
	}
	var identities map[string]authn.Identity
	if workloadTLS != nil {
		if err := json.Unmarshal([]byte(os.Getenv("DMP_MTLS_IDENTITIES")), &identities); err != nil || len(identities) == 0 {
			return nil, fmt.Errorf("DMP_MTLS_IDENTITIES must bind workload URIs to tenants and scopes")
		}
		for value, principal := range identities {
			uri, err := url.Parse(value)
			if err != nil || uri.Scheme != "spiffe" || uri.Host == "" || principal.Caller == "" || principal.Tenant == "" || len(principal.Scopes) == 0 {
				return nil, fmt.Errorf("invalid DMP workload identity binding")
			}
		}
	}
	cfg := &Config{
		MTLSIdentities:          identities,
		RevocationJournalDir:    os.Getenv("DMP_REVOCATION_JOURNAL_DIR"),
		TLS:                     workloadTLS,
		ServiceName:             getEnv("SERVICE_NAME", "open-ads-dmp"),
		Environment:             getEnv("ENVIRONMENT", "development"),
		ConfigVersion:           getEnv("CONFIG_VERSION", "dev"),
		Port:                    port,
		ClickHouseAddr:          getEnv("CLICKHOUSE_ADDR", "127.0.0.1:9000"),
		ClickHouseUser:          getEnv("CLICKHOUSE_USER", "dmp_user"),
		ClickHousePassword:      getEnv("CLICKHOUSE_PASSWORD", "dmp_clickhouse_password"),
		ClickHouseDatabase:      getEnv("CLICKHOUSE_DATABASE", "dmp"),
		ValkeyAddr:              getEnv("VALKEY_ADDR", "127.0.0.1:6379"),
		ValkeyUser:              getEnv("DMP_VALKEY_USER", "dmp"),
		ValkeyPassword:          getEnv("DMP_VALKEY_PASSWORD", "dmp_valkey_password"),
		RequestTimeout:          time.Duration(requestTimeout) * time.Millisecond,
		AdminToken:              strings.TrimSpace(getEnv("DMP_ADMIN_TOKEN", "")),
		AdminTenantID:           strings.TrimSpace(getEnv("DMP_ADMIN_TENANT_ID", "")),
		AdminActor:              getEnv("DMP_ADMIN_ACTOR", "dmp-admin"),
		InternalToken:           strings.TrimSpace(getEnv("DMP_INTERNAL_TOKEN", "")),
		MembershipRetentionDays: retentionDays,
		EventRetentionDays:      eventRetentionDays,
		PhysicalDeleteGraceMins: graceMins,
		PhysicalDeleteSLADays:   slaDays,
		RetentionInterval:       time.Duration(retentionIntervalMins) * time.Minute,
		LogLevel:                getEnv("LOG_LEVEL", "INFO"),
	}
	if !validLogLevel(cfg.LogLevel) {
		return nil, fmt.Errorf("invalid log level: %q", cfg.LogLevel)
	}

	if cfg.Port <= 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("invalid port: %d", cfg.Port)
	}
	if cfg.RequestTimeout <= 0 {
		return nil, fmt.Errorf("request timeout must be positive")
	}
	if (cfg.AdminToken == "") != (cfg.AdminTenantID == "") {
		return nil, fmt.Errorf("DMP_ADMIN_TOKEN and DMP_ADMIN_TENANT_ID must be configured together")
	}
	if cfg.AdminToken != "" && len(cfg.AdminToken) < 32 {
		return nil, fmt.Errorf("DMP_ADMIN_TOKEN must be at least 32 characters")
	}
	if cfg.AdminTenantID != "" {
		if err := domain.ValidateUUID32(strings.ReplaceAll(cfg.AdminTenantID, "-", "")); err != nil {
			return nil, fmt.Errorf("invalid DMP_ADMIN_TENANT_ID: %w", err)
		}
	}
	if cfg.AdminActor == "" {
		return nil, fmt.Errorf("DMP_ADMIN_ACTOR must not be empty")
	}
	if cfg.InternalToken != "" && len(cfg.InternalToken) < 32 {
		return nil, fmt.Errorf("DMP_INTERNAL_TOKEN must be at least 32 characters")
	}
	// Approved ceilings: identity mappings at most 3 months, events at most
	// 12 months, physical deletion within 30 days of the trigger.
	if cfg.MembershipRetentionDays < 1 || cfg.MembershipRetentionDays > 92 {
		return nil, fmt.Errorf("DMP_MEMBERSHIP_RETENTION_DAYS must be between 1 and 92")
	}
	if cfg.EventRetentionDays < 1 || cfg.EventRetentionDays > 365 {
		return nil, fmt.Errorf("DMP_EVENT_RETENTION_DAYS must be between 1 and 365")
	}
	if cfg.PhysicalDeleteSLADays < 1 || cfg.PhysicalDeleteSLADays > 30 {
		return nil, fmt.Errorf("DMP_PHYSICAL_DELETE_SLA_DAYS must be between 1 and 30")
	}
	if cfg.PhysicalDeleteGraceMins < 0 {
		return nil, fmt.Errorf("DMP_PHYSICAL_DELETE_GRACE_MINUTES must not be negative")
	}
	if cfg.RetentionInterval < time.Minute {
		return nil, fmt.Errorf("DMP_RETENTION_INTERVAL_MINUTES must be at least 1")
	}

	if os.Getenv("OPENADS_DEPLOYMENT_PROFILE") == "shared" && (cfg.RevocationJournalDir == "" || cfg.AdminToken == "" || cfg.InternalToken == "") {
		return nil, fmt.Errorf("shared profile requires independent revocation journal and configured tenant services")
	}
	return cfg, nil
}

func validLogLevel(level string) bool {
	switch strings.ToUpper(level) {
	case "DEBUG", "INFO", "WARN", "ERROR":
		return true
	default:
		return false
	}
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

func getEnvInt(key string, defaultVal int) (int, error) {
	if val := os.Getenv(key); val != "" {
		i, err := strconv.Atoi(val)
		if err != nil {
			return 0, fmt.Errorf("invalid integer environment variable %s: %w", key, err)
		}
		return i, nil
	}
	return defaultVal, nil
}
