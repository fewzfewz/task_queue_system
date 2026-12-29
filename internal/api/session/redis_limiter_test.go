package session

import (
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestRedisLimiterSharesLimitAndExpiresKeys(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	a := NewRedisLimiter(client, "test:limit:", 2, time.Minute)
	b := NewRedisLimiter(client, "test:limit:", 2, time.Minute)
	if !a.Allow("client") || !b.Allow("client") || a.Allow("client") {
		t.Fatal("limit was not shared across limiter instances")
	}
	mr.FastForward(time.Minute + time.Millisecond)
	if !b.Allow("client") {
		t.Fatal("expired rate limit key still blocks requests")
	}
}
