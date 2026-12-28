package redisutil

import (
	"crypto/tls"
	"testing"

	"github.com/redis/go-redis/v9"
	"task-queue-system/internal/config"
)

func TestNewClientTLSOptions(t *testing.T) {
	client := NewClient(&config.Config{
		RedisHost:          "redis.example.internal:6379",
		RedisTLS:           true,
		RedisTLSServerName: "redis.example.internal",
	})
	t.Cleanup(func() { _ = client.Close() })

	standalone, ok := client.(*redis.Client)
	if !ok {
		t.Fatalf("expected standalone Redis client, got %T", client)
	}
	tlsConfig := standalone.Options().TLSConfig
	if tlsConfig == nil || tlsConfig.MinVersion != tls.VersionTLS12 || tlsConfig.ServerName != "redis.example.internal" {
		t.Fatalf("unexpected Redis TLS configuration: %+v", tlsConfig)
	}
}
