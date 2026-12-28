package config

import "testing"

func TestConfigValidate(t *testing.T) {
	t.Run("valid config", func(t *testing.T) {
		cfg := &Config{
			ServerPort:   "8080",
			RedisHost:    "localhost:6379",
			ApiKey:       "secret",
			StoreBackend: "redis",
			LogLevel:     "info",
		}

		if err := cfg.Validate(); err != nil {
			t.Fatalf("expected valid config, got error: %v", err)
		}
	})

	t.Run("missing redis host", func(t *testing.T) {
		cfg := &Config{
			ServerPort: "8080",
			ApiKey:     "secret",
		}

		if err := cfg.Validate(); err == nil {
			t.Fatal("expected validation error for missing redis host")
		}
	})

	t.Run("missing port", func(t *testing.T) {
		cfg := &Config{
			RedisHost: "localhost:6379",
			ApiKey:    "secret",
		}

		if err := cfg.Validate(); err == nil {
			t.Fatal("expected validation error for missing port")
		}
	})

	t.Run("missing api key", func(t *testing.T) {
		cfg := &Config{
			ServerPort: "8080",
			RedisHost:  "localhost:6379",
		}

		if err := cfg.Validate(); err == nil {
			t.Fatal("expected validation error for missing api key")
		}
	})
}

func TestLoadDoesNotSubstituteExampleCredentials(t *testing.T) {
	t.Setenv("API_KEY", "")
	t.Setenv("ADMIN_PASSWORD", "")
	cfg := Load()
	if cfg.ApiKey != "" || cfg.AdminPassword != "" {
		t.Fatal("empty credentials must stay empty so startup fails closed")
	}
}

func TestLoadRedisTLSAndSentinelCredentials(t *testing.T) {
	t.Setenv("REDIS_TLS", "true")
	t.Setenv("REDIS_TLS_SERVER_NAME", "redis.example.internal")
	t.Setenv("REDIS_SENTINEL_ADDRS", "sentinel.example.internal:26379")
	t.Setenv("REDIS_SENTINEL_MASTER", "mymaster")
	t.Setenv("REDIS_SENTINEL_PASSWORD", "sentinel-secret")
	cfg := Load()
	if !cfg.RedisTLS || cfg.RedisTLSServerName != "redis.example.internal" || cfg.RedisSentinelPassword != "sentinel-secret" {
		t.Fatal("Redis security settings were not loaded")
	}
}

func TestOIDCRequiresMappedGroupAndProvider(t *testing.T) {
	base := Config{ServerPort: "8080", RedisHost: "localhost:6379", ApiKey: "key", StoreBackend: "redis", LogLevel: "info"}
	base.OIDCRequireSSO = true
	if err := base.Validate(); err == nil {
		t.Fatal("SSO requirement without an identity provider was accepted")
	}
	base.OIDCIssuerURL = "https://id.example.com"
	base.OIDCClientID = "client"
	base.OIDCClientSecret = "secret"
	base.OIDCRedirectURL = "https://queue.example.com/api/v1/oidc/callback"
	if err := base.Validate(); err == nil {
		t.Fatal("identity provider without mapped groups was accepted")
	}
	base.OIDCViewerGroup = "viewers"
	if err := base.Validate(); err != nil {
		t.Fatalf("valid identity provider was rejected: %v", err)
	}
}
