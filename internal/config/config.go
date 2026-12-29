// Package config provides application-wide configuration loaded from environment variables.
package config

import (
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Config holds the configuration for both API and Worker.
type Config struct {
	// ServerPort is the HTTP port the API will listen on. Default: 8080
	ServerPort string
	// MetricsPort is the API's internal Prometheus listener, separate from public HTTP.
	MetricsPort string

	// RedisHost is the Redis server address, e.g. "localhost:6379".
	RedisHost string
	// RedisSentinelAddrs is a comma-separated list of sentinel addresses.
	RedisSentinelAddrs string
	// RedisSentinelMaster is the name of the sentinel master.
	RedisSentinelMaster string
	// RedisSentinelPassword authenticates with Sentinel, independently of Redis.
	RedisSentinelPassword string
	// RedisClusterAddrs is a comma-separated list of cluster node addresses.
	RedisClusterAddrs string

	// RedisPassword is the password to authenticate with Redis, if any.
	RedisPassword string
	// RedisTLS enables TLS for standalone or Sentinel-managed Redis connections.
	RedisTLS bool
	// RedisTLSServerName overrides the TLS server name when the endpoint requires it.
	RedisTLSServerName string

	// RedisDB is the database number to use. Default: 0
	RedisDB int

	// ApiKey is the required secret for protected endpoints.
	ApiKey string

	// AdminUsername is the login username for the web UI.
	AdminUsername string

	// AdminPassword is the login password for the web UI.
	AdminPassword string

	// ReadonlyUsername/ReadonlyPassword optionally define a second UI account
	// with viewer-only (no state-changing) permissions. Empty disables it.
	ReadonlyUsername string
	ReadonlyPassword string

	// SessionTTLSeconds is how long an operator UI session lasts before the
	// session cookie expires. Default: 28800 (8 hours).
	SessionTTLSeconds int

	// LoginRateLimit is the maximum number of login attempts per IP per minute.
	// Default: 5.
	LoginRateLimit int
	// TrustedProxyCIDRs lists ingress proxy ranges allowed to supply X-Forwarded-For.
	TrustedProxyCIDRs string

	// OIDC settings enable optional operator SSO with group-based roles.
	OIDCIssuerURL    string
	OIDCClientID     string
	OIDCClientSecret string
	OIDCRedirectURL  string
	OIDCAdminGroup   string
	OIDCViewerGroup  string
	OIDCRequireSSO   bool

	// WorkerAddr is the base address of the worker's HTTP server, used to proxy
	// circuit-breaker access through the API. Default: "localhost:8081".
	WorkerAddr string

	// JobRateLimit is the global throughput limit for worker tasks (JPS).
	// Default: 0 (unlimited)
	JobRateLimit float64

	// LogLevel is the minimum level to log (info, error, debug).
	// Default: info
	LogLevel string

	// MaxQueueSize is the maximum number of pending jobs allowed in the queue.
	// Default: 10000 (0 = unlimited)
	MaxQueueSize int64

	// StoreBackend determines where job states are persisted (redis, postgres, dual).
	// Default: redis
	StoreBackend string

	// PostgresConnStr is the DSN for the Postgres database.
	PostgresConnStr string

	// DrainTimeoutSeconds is the maximum time to wait for a worker to finish
	// in-flight jobs before force exiting during a graceful shutdown.
	// Default: 60 seconds.
	DrainTimeoutSeconds int

	// WorkerPoolSize is the number of goroutines the worker process starts.
	// Default: 50.
	WorkerPoolSize int

	// WorkerPort is the HTTP port the worker's metrics/health server listens on.
	// Default: "8081"
	WorkerPort string

	// SchedulerPort is the HTTP port the scheduler's health server listens on.
	// Default: "8082"
	SchedulerPort string

	// TenantRateLimit is the max requests per second per tenant. Default: 0 (unlimited).
	TenantRateLimit int64

	// SLATargetSeconds is the target execution time in seconds for SLA compliance.
	// Default: 5.
	SLATargetSeconds int

	// OTELExporterOTLPEndpoint is the OpenTelemetry OTLP/HTTP endpoint.
	// When set, traces are exported via OTLP. When empty, no tracing SDK is initialized.
	// Example: "localhost:4318"
	OTELExporterOTLPEndpoint string

	// RegisterRateLimit is the maximum client registrations per IP per minute.
	// Default: 10. Set to 0 to disable.
	RegisterRateLimit int
	// PublicRegistrationEnabled allows unauthenticated tenant registration.
	// Operators can always register tenants through POST /api/v1/clients.
	PublicRegistrationEnabled bool

	// ArchiveAgeDays determines how old a completed/failed job must be before
	// the scheduler moves it to the archive table or purges it from memory.
	// Default: 7. Set to 0 to disable archiving.
	ArchiveAgeDays int
	// RetentionDays deletes archived and dead-letter jobs after this many days.
	RetentionDays int
}

// Load reads environment variables and returns a populated Config with defaults.
func Load() *Config {
	return &Config{
		ServerPort:                getEnvOrDefault("PORT", "8080"),
		MetricsPort:               getEnvOrDefault("METRICS_PORT", "9091"),
		RedisHost:                 getEnvOrDefault("REDIS_HOST", "localhost:6379"),
		RedisSentinelAddrs:        getEnvOrDefault("REDIS_SENTINEL_ADDRS", ""),
		RedisSentinelMaster:       getEnvOrDefault("REDIS_SENTINEL_MASTER", ""),
		RedisSentinelPassword:     getEnvOrDefault("REDIS_SENTINEL_PASSWORD", ""),
		RedisClusterAddrs:         getEnvOrDefault("REDIS_CLUSTER_ADDRS", ""),
		RedisPassword:             getEnvOrDefault("REDIS_PASSWORD", ""),
		RedisTLS:                  getEnvOrDefault("REDIS_TLS", "false") == "true",
		RedisTLSServerName:        getEnvOrDefault("REDIS_TLS_SERVER_NAME", ""),
		RedisDB:                   getEnvAsInt("REDIS_DB", 0),
		ApiKey:                    os.Getenv("API_KEY"),
		AdminUsername:             getEnvOrDefault("ADMIN_USERNAME", "admin"),
		AdminPassword:             os.Getenv("ADMIN_PASSWORD"),
		ReadonlyUsername:          getEnvOrDefault("READONLY_USERNAME", ""),
		ReadonlyPassword:          getEnvOrDefault("READONLY_PASSWORD", ""),
		SessionTTLSeconds:         getEnvAsInt("SESSION_TTL_SECONDS", 28800),
		LoginRateLimit:            getEnvAsInt("LOGIN_RATE_LIMIT", 5),
		TrustedProxyCIDRs:         os.Getenv("TRUSTED_PROXY_CIDRS"),
		OIDCIssuerURL:             os.Getenv("OIDC_ISSUER_URL"),
		OIDCClientID:              os.Getenv("OIDC_CLIENT_ID"),
		OIDCClientSecret:          os.Getenv("OIDC_CLIENT_SECRET"),
		OIDCRedirectURL:           os.Getenv("OIDC_REDIRECT_URL"),
		OIDCAdminGroup:            os.Getenv("OIDC_ADMIN_GROUP"),
		OIDCViewerGroup:           os.Getenv("OIDC_VIEWER_GROUP"),
		OIDCRequireSSO:            getEnvOrDefault("OIDC_REQUIRE_SSO", "false") == "true",
		WorkerAddr:                getEnvOrDefault("WORKER_ADDR", "localhost:8081"),
		JobRateLimit:              getEnvAsFloat("JOB_RATE_LIMIT", 0.0),
		LogLevel:                  getEnvOrDefault("LOG_LEVEL", "info"),
		MaxQueueSize:              getEnvAsInt64("MAX_QUEUE_SIZE", 10000),
		StoreBackend:              getEnvOrDefault("STORE_BACKEND", "redis"),
		PostgresConnStr:           getEnvOrDefault("POSTGRES_CONN_STR", ""),
		DrainTimeoutSeconds:       getEnvAsInt("DRAIN_TIMEOUT", 60),
		WorkerPoolSize:            getEnvAsInt("WORKER_POOL_SIZE", 50),
		WorkerPort:                getEnvOrDefault("WORKER_PORT", "8081"),
		SchedulerPort:             getEnvOrDefault("SCHEDULER_PORT", "8082"),
		TenantRateLimit:           getEnvAsInt64("TENANT_RATE_LIMIT", 0),
		SLATargetSeconds:          getEnvAsInt("SLA_TARGET_SECONDS", 5),
		OTELExporterOTLPEndpoint:  getEnvOrDefault("OTEL_EXPORTER_OTLP_ENDPOINT", ""),
		RegisterRateLimit:         getEnvAsInt("REGISTER_RATE_LIMIT", 10),
		PublicRegistrationEnabled: getEnvOrDefault("PUBLIC_REGISTRATION_ENABLED", "true") == "true",
		ArchiveAgeDays:            getEnvAsInt("ARCHIVE_AGE_DAYS", 7),
		RetentionDays:             getEnvAsInt("RETENTION_DAYS", 30),
	}
}

// Validate checks for critical configuration errors.
func (c *Config) Validate() error {
	if c.RedisHost == "" && c.RedisSentinelAddrs == "" && c.RedisClusterAddrs == "" {
		return fmt.Errorf("one of REDIS_HOST, REDIS_SENTINEL_ADDRS, or REDIS_CLUSTER_ADDRS is required")
	}
	if c.RedisSentinelAddrs != "" && c.RedisSentinelMaster == "" {
		return fmt.Errorf("REDIS_SENTINEL_MASTER is required when using REDIS_SENTINEL_ADDRS")
	}
	if c.RedisSentinelMaster != "" && c.RedisSentinelAddrs == "" {
		return fmt.Errorf("REDIS_SENTINEL_ADDRS is required when using REDIS_SENTINEL_MASTER")
	}
	if c.RedisSentinelPassword != "" && c.RedisSentinelAddrs == "" {
		return fmt.Errorf("REDIS_SENTINEL_ADDRS is required when using REDIS_SENTINEL_PASSWORD")
	}
	if c.ServerPort == "" {
		return fmt.Errorf("PORT is required")
	}
	if c.MetricsPort != "" && c.MetricsPort == c.ServerPort {
		return fmt.Errorf("METRICS_PORT must differ from PORT")
	}
	if c.RetentionDays < 0 {
		return fmt.Errorf("RETENTION_DAYS cannot be negative")
	}
	for _, raw := range strings.Split(c.TrustedProxyCIDRs, ",") {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if _, err := netip.ParsePrefix(raw); err != nil {
			return fmt.Errorf("invalid TRUSTED_PROXY_CIDRS entry %q: %w", raw, err)
		}
	}
	if c.ApiKey == "" {
		return fmt.Errorf("API_KEY is required")
	}
	if c.OIDCIssuerURL != "" || c.OIDCClientID != "" || c.OIDCClientSecret != "" || c.OIDCRedirectURL != "" || c.OIDCAdminGroup != "" || c.OIDCViewerGroup != "" {
		if c.OIDCIssuerURL == "" || c.OIDCClientID == "" || c.OIDCClientSecret == "" || c.OIDCRedirectURL == "" {
			return fmt.Errorf("OIDC_ISSUER_URL, OIDC_CLIENT_ID, OIDC_CLIENT_SECRET and OIDC_REDIRECT_URL are required together")
		}
		if c.OIDCAdminGroup == "" && c.OIDCViewerGroup == "" {
			return fmt.Errorf("OIDC_ADMIN_GROUP or OIDC_VIEWER_GROUP is required to grant access")
		}
		for _, raw := range []string{c.OIDCIssuerURL, c.OIDCRedirectURL} {
			u, err := url.Parse(raw)
			if err != nil || u.Host == "" || (u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"))) {
				return fmt.Errorf("OIDC URLs must use HTTPS (HTTP is allowed only for localhost)")
			}
		}
		if !strings.HasSuffix(c.OIDCRedirectURL, "/api/v1/oidc/callback") {
			return fmt.Errorf("OIDC_REDIRECT_URL must end in /api/v1/oidc/callback")
		}
	}
	if c.OIDCRequireSSO && c.OIDCIssuerURL == "" {
		return fmt.Errorf("OIDC_REQUIRE_SSO requires OIDC_ISSUER_URL")
	}
	switch c.StoreBackend {
	case "redis", "postgres", "dual":
	default:
		return fmt.Errorf("STORE_BACKEND must be one of: redis, postgres, dual (got %q)", c.StoreBackend)
	}
	if (c.StoreBackend == "postgres" || c.StoreBackend == "dual") && c.PostgresConnStr == "" {
		return fmt.Errorf("POSTGRES_CONN_STR is required when STORE_BACKEND is %s", c.StoreBackend)
	}
	switch c.LogLevel {
	case "info", "error", "debug":
	default:
		return fmt.Errorf("LOG_LEVEL must be one of: info, error, debug (got %q)", c.LogLevel)
	}
	return nil
}

// ── private helpers ───────────────────────────────────────────────────────────

func getEnvOrDefault(key, defaultVal string) string {
	if val := os.Getenv(key); val != "" {
		return val
	}
	return defaultVal
}

func getEnvAsInt(key string, defaultVal int) int {
	str := os.Getenv(key)
	if str == "" {
		return defaultVal
	}
	if v, err := strconv.Atoi(str); err == nil {
		return v
	}
	return defaultVal
}
func getEnvAsFloat(key string, defaultVal float64) float64 {
	str := os.Getenv(key)
	if str == "" {
		return defaultVal
	}
	if v, err := strconv.ParseFloat(str, 64); err == nil {
		return v
	}
	return defaultVal
}
func getEnvAsInt64(key string, defaultVal int64) int64 {
	str := os.Getenv(key)
	if str == "" {
		return defaultVal
	}
	if v, err := strconv.ParseInt(str, 10, 64); err == nil {
		return v
	}
	return defaultVal
}
