// Package session provides server-side sessions and a login rate limiter
// used to authenticate the operator UI without exposing the shared API key.
package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Session is a server-side operator session. The browser only ever holds the
// opaque session ID in an httpOnly cookie; the CSRF token is returned to the
// page so it can be echoed back on state-changing requests.
type Session struct {
	ID        string    `json:"id"`
	Username  string    `json:"username"`
	Role      string    `json:"role"`
	CSRF      string    `json:"csrf"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Store is the session storage interface implemented by MemoryStore and RedisStore.
type Store interface {
	TTL() time.Duration
	Create(username, role string) (*Session, error)
	Get(id string) (*Session, bool)
	Touch(id string) bool
	Delete(id string)
	Cleanup() int
}

// MemoryStore is an in-memory session store with fixed TTL expiry.
type MemoryStore struct {
	mu    sync.Mutex
	ttl   time.Duration
	items map[string]*Session
}

// NewStore creates an in-memory session store whose sessions expire after ttl.
func NewStore(ttl time.Duration) *MemoryStore {
	return NewMemoryStore(ttl)
}

// NewMemoryStore creates a MemoryStore with fixed TTL expiry.
func NewMemoryStore(ttl time.Duration) *MemoryStore {
	return &MemoryStore{
		ttl:   ttl,
		items: make(map[string]*Session),
	}
}

// TTL returns the configured session lifetime.
func (s *MemoryStore) TTL() time.Duration { return s.ttl }

// Create issues a new session for the given username and role.
func (s *MemoryStore) Create(username, role string) (*Session, error) {
	id, err := newToken(32)
	if err != nil {
		return nil, err
	}
	csrf, err := newToken(32)
	if err != nil {
		return nil, err
	}

	sess := &Session{
		ID:        id,
		Username:  username,
		Role:      role,
		CSRF:      csrf,
		ExpiresAt: time.Now().Add(s.ttl),
	}

	s.mu.Lock()
	s.items[id] = sess
	s.mu.Unlock()
	return sess, nil
}

// Get returns the session if it exists and has not expired.
func (s *MemoryStore) Get(id string) (*Session, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, ok := s.items[id]
	if !ok {
		return nil, false
	}
	if time.Now().After(sess.ExpiresAt) {
		delete(s.items, id)
		return nil, false
	}
	return sess, true
}

// Touch extends the session lifetime by the configured TTL. Returns false if
// the session does not exist or has already expired.
func (s *MemoryStore) Touch(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	sess, ok := s.items[id]
	if !ok {
		return false
	}
	if time.Now().After(sess.ExpiresAt) {
		delete(s.items, id)
		return false
	}
	sess.ExpiresAt = time.Now().Add(s.ttl)
	return true
}

// Delete removes a session, invalidating it immediately.
func (s *MemoryStore) Delete(id string) {
	s.mu.Lock()
	delete(s.items, id)
	s.mu.Unlock()
}

// Cleanup removes all expired sessions. Call periodically.
func (s *MemoryStore) Cleanup() int {
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()

	n := 0
	for id, sess := range s.items {
		if now.After(sess.ExpiresAt) {
			delete(s.items, id)
			n++
		}
	}
	return n
}

// RedisStore is a distributed Redis-backed session store for multi-pod deployments.
type RedisStore struct {
	client redis.UniversalClient
	ttl    time.Duration
	prefix string
}

// NewRedisStore creates a distributed session store backed by Redis.
func NewRedisStore(client redis.UniversalClient, ttl time.Duration) *RedisStore {
	return &RedisStore{
		client: client,
		ttl:    ttl,
		prefix: "task_queue:session:",
	}
}

func (s *RedisStore) Client() redis.UniversalClient { return s.client }

// TTL returns the configured session lifetime.
func (s *RedisStore) TTL() time.Duration { return s.ttl }

// Create issues a new session and saves it in Redis with the configured TTL.
func (s *RedisStore) Create(username, role string) (*Session, error) {
	id, err := newToken(32)
	if err != nil {
		return nil, err
	}
	csrf, err := newToken(32)
	if err != nil {
		return nil, err
	}

	sess := &Session{
		ID:        id,
		Username:  username,
		Role:      role,
		CSRF:      csrf,
		ExpiresAt: time.Now().UTC().Add(s.ttl),
	}

	data, err := json.Marshal(sess)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := s.client.Set(ctx, s.prefix+id, data, s.ttl).Err(); err != nil {
		return nil, err
	}
	return sess, nil
}

// Get fetches the session from Redis. Returns false if missing or expired.
func (s *RedisStore) Get(id string) (*Session, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	data, err := s.client.Get(ctx, s.prefix+id).Bytes()
	if err != nil {
		return nil, false
	}

	var sess Session
	if err := json.Unmarshal(data, &sess); err != nil {
		return nil, false
	}

	if time.Now().UTC().After(sess.ExpiresAt) {
		_ = s.client.Del(ctx, s.prefix+id).Err()
		return nil, false
	}
	return &sess, true
}

// Touch extends the session TTL in Redis.
func (s *RedisStore) Touch(id string) bool {
	sess, ok := s.Get(id)
	if !ok {
		return false
	}
	sess.ExpiresAt = time.Now().UTC().Add(s.ttl)
	data, err := json.Marshal(sess)
	if err != nil {
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	return s.client.Set(ctx, s.prefix+id, data, s.ttl).Err() == nil
}

// Delete removes the session from Redis immediately.
func (s *RedisStore) Delete(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	_ = s.client.Del(ctx, s.prefix+id).Err()
}

// Cleanup is a no-op for RedisStore because Redis automatically evicts expired keys via TTL.
func (s *RedisStore) Cleanup() int {
	return 0
}

func newToken(bytes int) (string, error) {
	buf := make([]byte, bytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// LoginLimiter is a simple per-key (client IP) rate limiter used to slow down
// online brute-force attempts against the login endpoint.
type LoginLimiter struct {
	mu     sync.Mutex
	max    int
	window time.Duration
	hits   map[string][]time.Time
}

// Limiter is shared by local and Redis-backed public endpoint limiters.
type Limiter interface{ Allow(key string) bool }

// RedisLimiter shares a fixed-window limit across API replicas. Every key has
// a TTL, so client addresses cannot grow the keyspace forever.
type RedisLimiter struct {
	client redis.UniversalClient
	prefix string
	max    int
	window time.Duration
}

var incrementLimit = redis.NewScript(`
local count = redis.call('INCR', KEYS[1])
if count == 1 then redis.call('PEXPIRE', KEYS[1], ARGV[1]) end
return count`)

func NewRedisLimiter(client redis.UniversalClient, prefix string, max int, window time.Duration) *RedisLimiter {
	return &RedisLimiter{client: client, prefix: prefix, max: max, window: window}
}

func (l *RedisLimiter) Allow(key string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	count, err := incrementLimit.Run(ctx, l.client, []string{l.prefix + key}, l.window.Milliseconds()).Int64()
	return err == nil && count <= int64(l.max)
}

// NewLoginLimiter allows at most max attempts per window per key.
func NewLoginLimiter(max int, window time.Duration) *LoginLimiter {
	if max <= 0 {
		max = 5
	}
	if window <= 0 {
		window = time.Minute
	}
	return &LoginLimiter{
		max:    max,
		window: window,
		hits:   make(map[string][]time.Time),
	}
}

// Allow records an attempt for the key and reports whether it is permitted.
func (l *LoginLimiter) Allow(key string) bool {
	now := time.Now()

	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.Add(-l.window)
	recent := l.hits[key][:0]
	for _, t := range l.hits[key] {
		if t.After(cutoff) {
			recent = append(recent, t)
		}
	}
	l.hits[key] = recent

	if len(recent) >= l.max {
		return false
	}
	l.hits[key] = append(l.hits[key], now)
	return true
}
