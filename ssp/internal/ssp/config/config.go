package config

import (
	"encoding/hex"
	"fmt"
	"github.com/songfei1983/open-ads/identity/securehttp"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime configuration for the SSP service.
type Config struct {
	TLS           *securehttp.Config
	ServiceName   string
	Environment   string
	ConfigVersion string
	Port          int

	// Database configuration (MariaDB ssp_db)
	DBHost     string
	DBPort     int
	DBUser     string
	DBPassword string
	DBName     string

	// Valkey configuration
	ValkeyAddr     string
	ValkeyUser     string
	ValkeyPassword string
	ValkeyTLS      bool

	// Internal service endpoints.
	DMPURL string
	DSPURL string

	// Control plane. The management API is tenant scoped: one ssp process
	// serves exactly one tenant and never trusts a tenant from the request.
	AudienceKey   string
	AdminTenantID string
	AdminToken    string
	InternalToken string
	// FinanceToken optionally authorises the ledger-only finance surface. When
	// unset the admin token also grants it (sandbox default).
	FinanceToken    string
	ConfigPublisher bool

	// AllowPrivateCallbacks waives the outbound private-address guard. It is a
	// sandbox-only switch: peers live on a private container network there.
	AllowPrivateCallbacks bool
	// PublicBaseURL is the externally reachable SSP origin. When set, every
	// callback URL minted by the server uses it instead of request Host or
	// X-Forwarded-Proto. Production deployments must set it behind a proxy.
	PublicBaseURL string
	// RequestSignatureTTL is the allowed clock skew for signed Supply calls.
	RequestSignatureTTL time.Duration
	// RequireSupplySignature rejects unsigned Supply requests. Signing is on by
	// default; the local Compose sandbox may opt out explicitly.
	RequireSupplySignature bool
	// SupplyAllowedCIDRs, when non-empty, restricts both Supply ingress routes
	// to the listed source networks. Empty means no source-IP restriction.
	SupplyAllowedCIDRs []*net.IPNet
	// MaxInflightAuctions bounds concurrent bidding requests. Zero disables the
	// guard (tests and explicit opt-out only).
	MaxInflightAuctions int
	// DSP circuit breaker. Zero failures disables the breaker (tests only).
	DSPCircuitBreakerFailures int
	DSPCircuitBreakerCooldown time.Duration
	// Outbound DSP request signing keys. Empty disables the signature headers;
	// external integrations must configure them and verify the v1 signature.
	DSPBidSigningSecret      string
	DSPCallbackSigningSecret string

	// Read-only creative asset store shared with the DSP writer.
	AssetStoreRoot string

	// Token keys. Without them the renderer and event tracker stay disabled
	// and filled responses cannot be produced.
	TokenKey        string
	TokenKeyVersion uint32
	RenderTokenTTL  time.Duration
	EventTokenTTL   time.Duration

	// DMP adapter. Subject tokens are HMAC-SHA256 digests; the DMP never sees
	// the publisher-scoped pseudonym.
	DMPNamespace    string
	DMPProviderID   string
	DMPTenantID     string
	SubjectHMACKey  string
	MaxSegments     int
	ClientRateLimit int

	// Timeouts
	AuctionTimeout time.Duration
	DMPTimeout     time.Duration
	DSPTimeout     time.Duration

	// Observability
	LogLevel string
}

// Load loads configuration from environment variables with sensible defaults.
func Load() (*Config, error) {
	workloadTLS, err := securehttp.Load(true)
	if err != nil {
		return nil, err
	}
	port, err := getEnvInt("SSP_PORT", 8080)
	if err != nil {
		return nil, err
	}
	dbPort, err := getEnvInt("SSP_DB_PORT", 3306)
	if err != nil {
		return nil, err
	}
	auctionTimeout, err := getEnvInt("AUCTION_TIMEOUT_MS", 80)
	if err != nil {
		return nil, err
	}
	dmpTimeout, err := getEnvInt("DMP_TIMEOUT_MS", 15)
	if err != nil {
		return nil, err
	}
	dspTimeout, err := getEnvInt("DSP_TIMEOUT_MS", 50)
	if err != nil {
		return nil, err
	}
	valkeyTLS, err := getEnvBool("SSP_VALKEY_TLS")
	if err != nil {
		return nil, err
	}
	configPublisher, err := getEnvBool("SSP_CONFIG_PUBLISHER")
	if err != nil {
		return nil, err
	}
	allowPrivateCallbacks, err := getEnvBool("SSP_ALLOW_PRIVATE_CALLBACKS")
	if err != nil {
		return nil, err
	}
	// The encrypted token wire format stores a nonzero, one-byte key version.
	tokenKeyVersion, err := strconv.ParseUint(getEnv("SSP_TOKEN_KEY_VERSION", "1"), 10, 8)
	if err != nil || tokenKeyVersion == 0 {
		return nil, fmt.Errorf("SSP_TOKEN_KEY_VERSION must be between 1 and 255")
	}
	renderTokenTTL, err := getEnvInt("SSP_RENDER_TOKEN_TTL_SECONDS", 300)
	if err != nil {
		return nil, err
	}
	eventTokenTTL, err := getEnvInt("SSP_EVENT_TOKEN_TTL_SECONDS", 3600)
	if err != nil {
		return nil, err
	}
	maxSegments, err := getEnvInt("SSP_DMP_MAX_SEGMENTS", 10)
	if err != nil {
		return nil, err
	}
	clientRateLimit, err := getEnvInt("SSP_CLIENT_RATE_LIMIT_PER_SECOND", 0)
	if err != nil {
		return nil, err
	}
	supplyAllowedCIDRs, err := parseCIDRList(getEnv("SSP_SUPPLY_ALLOWED_CIDRS", ""))
	if err != nil {
		return nil, err
	}
	requestSignatureTTL, err := getEnvInt("SSP_REQUEST_SIGNATURE_TTL_SECONDS", 300)
	if err != nil {
		return nil, err
	}
	requireSupplySignature := true
	if raw := strings.TrimSpace(os.Getenv("SSP_REQUIRE_SUPPLY_SIGNATURE")); raw != "" {
		parsed, parseErr := strconv.ParseBool(raw)
		if parseErr != nil {
			return nil, fmt.Errorf("invalid boolean environment variable SSP_REQUIRE_SUPPLY_SIGNATURE: %w", parseErr)
		}
		requireSupplySignature = parsed
	}
	maxInflight, err := getEnvInt("SSP_MAX_INFLIGHT_AUCTIONS", 512)
	if err != nil {
		return nil, err
	}
	breakerFailures, err := getEnvInt("SSP_DSP_CIRCUIT_BREAKER_FAILURES", 5)
	if err != nil {
		return nil, err
	}
	breakerCooldown, err := getEnvInt("SSP_DSP_CIRCUIT_BREAKER_COOLDOWN_MS", 1000)
	if err != nil {
		return nil, err
	}
	cfg := &Config{
		TLS:             workloadTLS,
		ServiceName:     getEnv("SERVICE_NAME", "open-ads-ssp"),
		Environment:     getEnv("ENVIRONMENT", "development"),
		ConfigVersion:   getEnv("CONFIG_VERSION", "dev"),
		Port:            port,
		DBHost:          getEnv("SSP_DB_HOST", "127.0.0.1"),
		DBPort:          dbPort,
		DBUser:          getEnv("SSP_DB_USER", "ssp_user"),
		DBPassword:      getEnv("SSP_DB_PASSWORD", "ssp_pass"),
		DBName:          getEnv("SSP_DB_NAME", "ssp_db"),
		ValkeyAddr:      getEnv("VALKEY_ADDR", "127.0.0.1:6379"),
		ValkeyUser:      getEnv("SSP_VALKEY_USER", "ssp"),
		ValkeyPassword:  getEnv("SSP_VALKEY_PASSWORD", "ssp_valkey_password"),
		ValkeyTLS:       valkeyTLS,
		DMPURL:          strings.TrimRight(getEnv("DMP_URL", ""), "/"),
		DSPURL:          strings.TrimRight(getEnv("DSP_URL", ""), "/"),
		AudienceKey:     getEnv("OPENADS_AUDIENCE_KEY", ""),
		AdminTenantID:   getEnv("SSP_ADMIN_TENANT_ID", ""),
		AdminToken:      getEnv("SSP_ADMIN_TOKEN", ""),
		FinanceToken:    getEnv("SSP_FINANCE_TOKEN", ""),
		InternalToken:   getEnv("SSP_INTERNAL_TOKEN", ""),
		ConfigPublisher: configPublisher,

		// Sandbox-only: every peer sits on a private container network, so the
		// outbound private-address guard must be waived explicitly.
		AllowPrivateCallbacks:     allowPrivateCallbacks,
		PublicBaseURL:             strings.TrimRight(getEnv("SSP_PUBLIC_BASE_URL", ""), "/"),
		RequestSignatureTTL:       time.Duration(requestSignatureTTL) * time.Second,
		RequireSupplySignature:    requireSupplySignature,
		SupplyAllowedCIDRs:        supplyAllowedCIDRs,
		MaxInflightAuctions:       maxInflight,
		DSPCircuitBreakerFailures: breakerFailures,
		DSPCircuitBreakerCooldown: time.Duration(breakerCooldown) * time.Millisecond,
		DSPBidSigningSecret:       getEnv("SSP_DSP_BID_SIGNING_SECRET", ""),
		DSPCallbackSigningSecret:  getEnv("SSP_DSP_CALLBACK_SIGNING_SECRET", ""),
		AssetStoreRoot:            getEnv("OPENADS_ASSET_STORE_ROOT", "/var/openads/assets/ssp-read"),
		TokenKey:                  strings.TrimSpace(getEnv("SSP_TOKEN_KEY", "")),
		TokenKeyVersion:           uint32(tokenKeyVersion),
		RenderTokenTTL:            time.Duration(renderTokenTTL) * time.Second,
		EventTokenTTL:             time.Duration(eventTokenTTL) * time.Second,
		DMPNamespace:              getEnv("SSP_DMP_NAMESPACE", "publisher-account-v1"),
		DMPProviderID:             getEnv("SSP_DMP_PROVIDER_ID", ""),
		DMPTenantID:               getEnv("SSP_DMP_TENANT_ID", "tenant-default"),
		SubjectHMACKey:            strings.TrimSpace(getEnv("SSP_SUBJECT_HMAC_KEY", "")),
		MaxSegments:               maxSegments,
		ClientRateLimit:           clientRateLimit,
		AuctionTimeout:            time.Duration(auctionTimeout) * time.Millisecond,
		DMPTimeout:                time.Duration(dmpTimeout) * time.Millisecond,
		DSPTimeout:                time.Duration(dspTimeout) * time.Millisecond,
		LogLevel:                  getEnv("LOG_LEVEL", "INFO"),
	}
	if !validLogLevel(cfg.LogLevel) {
		return nil, fmt.Errorf("invalid log level: %q", cfg.LogLevel)
	}

	if cfg.Port <= 0 || cfg.Port > 65535 {
		return nil, fmt.Errorf("invalid port: %d", cfg.Port)
	}
	if cfg.DBPort <= 0 || cfg.DBPort > 65535 {
		return nil, fmt.Errorf("invalid database port: %d", cfg.DBPort)
	}
	if cfg.AuctionTimeout <= 0 || cfg.DMPTimeout <= 0 || cfg.DSPTimeout <= 0 {
		return nil, fmt.Errorf("timeouts must be positive")
	}
	if cfg.RenderTokenTTL <= 0 || cfg.EventTokenTTL <= 0 {
		return nil, fmt.Errorf("token TTLs must be positive")
	}
	if cfg.MaxSegments <= 0 || cfg.MaxSegments > 100 {
		return nil, fmt.Errorf("SSP_DMP_MAX_SEGMENTS must be between 1 and 100")
	}
	if cfg.ClientRateLimit < 0 {
		return nil, fmt.Errorf("SSP_CLIENT_RATE_LIMIT_PER_SECOND must not be negative")
	}
	if cfg.RequestSignatureTTL <= 0 {
		return nil, fmt.Errorf("SSP_REQUEST_SIGNATURE_TTL_SECONDS must be positive")
	}
	if cfg.MaxInflightAuctions < 0 {
		return nil, fmt.Errorf("SSP_MAX_INFLIGHT_AUCTIONS must not be negative")
	}
	if cfg.DSPCircuitBreakerFailures < 0 || cfg.DSPCircuitBreakerCooldown < 0 {
		return nil, fmt.Errorf("DSP circuit breaker settings must not be negative")
	}
	if cfg.DSPCircuitBreakerFailures > 0 && cfg.DSPCircuitBreakerCooldown == 0 {
		return nil, fmt.Errorf("SSP_DSP_CIRCUIT_BREAKER_COOLDOWN_MS must be positive when the breaker is enabled")
	}
	if cfg.DSPBidSigningSecret != "" && len(cfg.DSPBidSigningSecret) < 32 {
		return nil, fmt.Errorf("SSP_DSP_BID_SIGNING_SECRET must be at least 32 characters")
	}
	if cfg.DSPCallbackSigningSecret != "" && len(cfg.DSPCallbackSigningSecret) < 32 {
		return nil, fmt.Errorf("SSP_DSP_CALLBACK_SIGNING_SECRET must be at least 32 characters")
	}
	if cfg.PublicBaseURL != "" {
		origin, err := url.Parse(cfg.PublicBaseURL)
		if err != nil || origin.Host == "" || (origin.Scheme != "http" && origin.Scheme != "https") || origin.RawQuery != "" || origin.Fragment != "" || (origin.Path != "" && origin.Path != "/") || origin.User != nil {
			return nil, fmt.Errorf("SSP_PUBLIC_BASE_URL must be a bare http(s) origin without path, query or userinfo")
		}
		cfg.PublicBaseURL = origin.Scheme + "://" + origin.Host
	}
	if cfg.TokenKey != "" {
		key, err := hex.DecodeString(cfg.TokenKey)
		if err != nil || len(key) != 32 {
			return nil, fmt.Errorf("SSP_TOKEN_KEY must be 32 bytes of hex")
		}
	}
	if cfg.SubjectHMACKey != "" {
		key, err := hex.DecodeString(cfg.SubjectHMACKey)
		if err != nil || len(key) < 32 {
			return nil, fmt.Errorf("SSP_SUBJECT_HMAC_KEY must be at least 32 bytes of hex")
		}
	}
	if cfg.AudienceKey != "" && (len(cfg.AudienceKey) < 32 || cfg.AdminTenantID == "") {
		return nil, fmt.Errorf("OPENADS_AUDIENCE_KEY requires tenant and at least 32 bytes")
	}
	if cfg.AdminTenantID != "" {
		tenant := strings.ToLower(strings.ReplaceAll(cfg.AdminTenantID, "-", ""))
		if len(tenant) != 32 {
			return nil, fmt.Errorf("SSP_ADMIN_TENANT_ID must be a UUID")
		}
		cfg.AdminTenantID = tenant
	}
	if cfg.AdminToken != "" {
		if cfg.AdminTenantID == "" || len(cfg.AdminToken) < 32 {
			return nil, fmt.Errorf("SSP_ADMIN_TOKEN requires SSP_ADMIN_TENANT_ID and at least 32 characters")
		}
	}
	if cfg.ConfigPublisher && cfg.AdminTenantID == "" {
		return nil, fmt.Errorf("SSP_CONFIG_PUBLISHER requires SSP_ADMIN_TENANT_ID")
	}

	if cfg.TLS != nil && ((cfg.DSPURL != "" && !strings.HasPrefix(cfg.DSPURL, "https://")) || (cfg.DMPURL != "" && !strings.HasPrefix(cfg.DMPURL, "https://"))) {
		return nil, fmt.Errorf("workload TLS requires HTTPS peer URLs")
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

func parseCIDRList(value string) ([]*net.IPNet, error) {
	var networks []*net.IPNet
	for _, raw := range strings.Split(value, ",") {
		part := strings.TrimSpace(raw)
		if part == "" {
			continue
		}
		if ip := net.ParseIP(part); ip != nil {
			if ip.To4() != nil {
				part += "/32"
			} else {
				part += "/128"
			}
		}
		_, network, err := net.ParseCIDR(part)
		if err != nil {
			return nil, fmt.Errorf("invalid SSP_SUPPLY_ALLOWED_CIDRS entry %q: %w", raw, err)
		}
		networks = append(networks, network)
	}
	return networks, nil
}

func getEnv(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

func getEnvBool(key string) (bool, error) {
	val := os.Getenv(key)
	if val == "" {
		return false, nil
	}
	parsed, err := strconv.ParseBool(val)
	if err != nil {
		return false, fmt.Errorf("invalid boolean environment variable %s: %w", key, err)
	}
	return parsed, nil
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
