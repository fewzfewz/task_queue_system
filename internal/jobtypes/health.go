package jobtypes

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	healthKey       = "task_queue:job_types:external_health"
	probeLeaseKey   = "task_queue:job_types:health_probe_lease"
	maxRecentRuns   = 50
	recentRunsTTL   = 24 * time.Hour
	probeStaleAfter = 2 * time.Minute
)

type probeResult struct {
	Status    string    `json:"status"`
	CheckedAt time.Time `json:"checked_at"`
	LatencyMS int64     `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
}

// ExternalHealth summarizes active probes and the last 50 real dispatches.
type ExternalHealth struct {
	Name           string    `json:"name"`
	Status         string    `json:"status"`
	CheckedAt      time.Time `json:"checked_at,omitempty"`
	LatencyMS      int64     `json:"latency_ms,omitempty"`
	LastError      string    `json:"last_error,omitempty"`
	RecentAttempts int       `json:"recent_attempts"`
	RecentFailures int       `json:"recent_failures"`
	FailureRate    float64   `json:"failure_rate"`
}

func recentRunsKey(name string) string { return "task_queue:job_types:recent_runs:" + name }

// ClaimProbeLease keeps concurrent Go worker replicas from probing the same
// external services on every tick.
func (s *Store) ClaimProbeLease(ctx context.Context, instanceID string, ttl time.Duration) (bool, error) {
	return s.redis.SetNX(ctx, probeLeaseKey, instanceID, ttl).Result()
}

func (s *Store) RecordProbe(ctx context.Context, name, status string, latency time.Duration, probeErr error) error {
	result := probeResult{Status: status, CheckedAt: time.Now().UTC(), LatencyMS: latency.Milliseconds()}
	if probeErr != nil {
		result.Error = probeErr.Error()
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return s.redis.HSet(ctx, healthKey, name, data).Err()
}

// RecordDispatch records one completed external HTTP attempt. Probes do not
// affect the failure rate.
func (s *Store) RecordDispatch(ctx context.Context, name string, success bool) error {
	value := "0"
	if !success {
		value = "1"
	}
	key := recentRunsKey(name)
	_, err := s.redis.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.LPush(ctx, key, value)
		pipe.LTrim(ctx, key, 0, maxRecentRuns-1)
		pipe.Expire(ctx, key, recentRunsTTL)
		return nil
	})
	return err
}

// ListExternalHealth excludes endpoint URLs and dispatch tokens.
func (s *Store) ListExternalHealth(ctx context.Context) ([]ExternalHealth, error) {
	types, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ExternalHealth, 0)
	for _, jt := range types {
		if jt.EndpointURL == "" {
			continue
		}
		health := ExternalHealth{Name: jt.Name, Status: "unknown"}
		if raw, err := s.redis.HGet(ctx, healthKey, jt.Name).Bytes(); err == nil {
			var probe probeResult
			if json.Unmarshal(raw, &probe) == nil {
				health.CheckedAt = probe.CheckedAt
				health.LatencyMS = probe.LatencyMS
				health.LastError = strings.ReplaceAll(probe.Error, jt.EndpointURL, "[endpoint]")
				if jt.DispatchToken != "" {
					health.LastError = strings.ReplaceAll(health.LastError, jt.DispatchToken, "[redacted]")
				}
				if len(health.LastError) > 200 {
					health.LastError = health.LastError[:200]
				}
				if time.Since(probe.CheckedAt) <= probeStaleAfter {
					health.Status = probe.Status
				}
			}
		} else if err != redis.Nil {
			return nil, fmt.Errorf("read external health for %q: %w", jt.Name, err)
		}
		runs, err := s.redis.LRange(ctx, recentRunsKey(jt.Name), 0, maxRecentRuns-1).Result()
		if err != nil {
			return nil, fmt.Errorf("read external dispatches for %q: %w", jt.Name, err)
		}
		health.RecentAttempts = len(runs)
		for _, run := range runs {
			if run == "1" {
				health.RecentFailures++
			}
		}
		if health.RecentAttempts > 0 {
			health.FailureRate = float64(health.RecentFailures) / float64(health.RecentAttempts)
		}
		out = append(out, health)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
