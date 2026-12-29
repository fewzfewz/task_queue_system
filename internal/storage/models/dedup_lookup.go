package models

import (
	"context"
	"errors"
	"fmt"

	"github.com/redis/go-redis/v9"
	"task-queue-system/internal/jobs"
)

// DedupLookup retrieves the job associated with an active tenant key.
type DedupLookup interface {
	GetByDedupKey(context.Context, string, string) (*jobs.Job, error)
}

func (s *InMemoryStore) GetByDedupKey(_ context.Context, key, tenantID string) (*jobs.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, job := range s.data {
		if job.TenantID == tenantID && job.DedupKey == key {
			copy := *job
			return &copy, nil
		}
	}
	return nil, ErrJobNotFound
}

func (s *RedisStore) GetByDedupKey(ctx context.Context, key, tenantID string) (*jobs.Job, error) {
	id, err := s.client.Get(ctx, fmt.Sprintf("dedup:%s:%s", tenantID, key)).Result()
	if errors.Is(err, redis.Nil) {
		return nil, ErrJobNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.GetByID(ctx, id)
}

func (s *DualStore) GetByDedupKey(ctx context.Context, key, tenantID string) (*jobs.Job, error) {
	lookup, ok := s.Primary.(DedupLookup)
	if !ok {
		return nil, fmt.Errorf("primary store does not support dedup lookup")
	}
	return lookup.GetByDedupKey(ctx, key, tenantID)
}
