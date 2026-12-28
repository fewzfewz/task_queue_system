// Package models defines the storage abstraction (Store interface) and a
// thread-safe in-memory implementation suitable for development and testing.
package models

import (
	"container/heap"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"task-queue-system/internal/jobs"
)

const dedupKeyTTL = 24 * time.Hour

// JobFilter holds search parameters for querying jobs.
type JobFilter struct {
	TenantID      string
	Status        string
	Type          string
	SearchQuery   string
	LabelKey      string
	LabelValue    string
	CreatedAfter  time.Time
	CreatedBefore time.Time
	Limit         int
	Offset        int
}

// ─── Store interface ──────────────────────────────────────────────────────────

// Store is the persistence contract for job records.
// Any concrete backend (in-memory, Postgres, Redis, etc.) must implement it.
type Store interface {
	// Save persists a job. Overwrites any existing record with the same ID.
	Save(ctx context.Context, job *jobs.Job) error

	// SaveBatch persists multiple jobs efficiently.
	SaveBatch(ctx context.Context, jobs []*jobs.Job) error

	// GetByID returns the job with the given ID.
	// Returns ErrJobNotFound if no record exists.
	GetByID(ctx context.Context, id string) (*jobs.Job, error)

	// UpdateStatus changes the status (and UpdatedAt/ProcessedBy) of an existing job.
	// Returns ErrJobNotFound if no record exists.
	UpdateStatus(ctx context.Context, id string, status jobs.JobStatus, workerID string) error

	// UpdateProgress sets the progress percentage (0.0 – 100.0) for an in-flight job.
	UpdateProgress(ctx context.Context, id string, progress float64) error

	// UpdateResult updates status, processor and the final result of the job.
	UpdateResult(ctx context.Context, id string, status jobs.JobStatus, workerID string, result interface{}) error

	// GetByWorkerAndStatus retrieves all jobs currently marked as being processed by a specific worker.
	GetByWorkerAndStatus(ctx context.Context, workerID string, status jobs.JobStatus) ([]*jobs.Job, error)

	// Enqueue adds a job for future processing.
	Enqueue(ctx context.Context, job *jobs.Job) error

	// Dequeue atomically moves a job to 'processing'.
	Dequeue(ctx context.Context, tenantID string, shardKey string) (*jobs.Job, error)

	// Heartbeat updates the liveness of an active job.
	Heartbeat(ctx context.Context, jobID string) error

	// Complete marks a job as successfully finished.
	Complete(ctx context.Context, jobID string, result interface{}) error

	// Fail handles job failures with optional requeue.
	Fail(ctx context.Context, jobID string, err error, requeue bool) error

	// ListJobs returns a paginated list of jobs for a tenant.
	ListJobs(ctx context.Context, tenantID string, status string, typeStr string, limit, offset int) ([]*jobs.Job, error)

	// SearchJobs returns a filtered, paginated list of jobs.
	SearchJobs(ctx context.Context, filter JobFilter) ([]*jobs.Job, error)

	// CountJobs returns the number of jobs matching the filter without loading records.
	CountJobs(ctx context.Context, filter JobFilter) (int64, error)

	// RecoverOrphans resets jobs from crashed workers back to 'pending'.
	RecoverOrphans(ctx context.Context, timeout time.Duration) (int64, error)
	// DLQ specific
	MoveToDLQ(ctx context.Context, jobID string, reason string) error
	ListDLQ(ctx context.Context, tenantID, jobType string, limit, offset int) ([]*jobs.Job, error)
	CountDLQ(ctx context.Context, tenantID, jobType string) (int64, error)
	DeleteDLQBefore(ctx context.Context, tenantID, jobType string, before time.Time) (int64, error)
	GetFromDLQ(ctx context.Context, jobID string) (*jobs.Job, error)
	DeleteFromDLQ(ctx context.Context, jobID string) error
	LogAuditAction(ctx context.Context, log *AuditLog) error
	ListAuditLogs(ctx context.Context, limit, offset int) ([]*AuditLog, error)

	// ArchiveOldJobs archives or purges jobs that are finalized and older than cutoff.
	ArchiveOldJobs(ctx context.Context, cutoff time.Time) (int64, error)

	// DLQ Management
	DeleteJob(ctx context.Context, jobID string) error
	DeleteJobsBefore(ctx context.Context, tenantID, status, jobType string, before time.Time) (int64, error)

	// IsDedupKeyTaken returns true if the given dedup_key already exists (exactly-once guard).
	IsDedupKeyTaken(ctx context.Context, dedupKey string, tenantID string) (bool, error)

	// GetByIDs returns multiple jobs by their IDs (for DAG dependency checks).
	GetByIDs(ctx context.Context, ids []string) ([]*jobs.Job, error)
	GetReadyDAGJobs(ctx context.Context, limit int) ([]*jobs.Job, error)
	GetDependentJobs(ctx context.Context, parentID string) ([]*jobs.Job, error)

	// GetQueueLengths returns pending job counts segmented by queue and tenant.
	GetQueueLengths(ctx context.Context) (map[string]map[string]int64, error)

	// Client Management
	RegisterClient(ctx context.Context, tenantID, apiKeyHash string) error
	VerifyClient(ctx context.Context, apiKeyHash string) (string, error)
	ListClients(ctx context.Context) ([]*ClientRecord, error)
	RevokeClient(ctx context.Context, tenantID string) error
}

// DeliveryOutbox atomically records a new job and its queue-delivery intent.
// A delivery remains pending until Redis enqueue has been confirmed.
type DeliveryOutbox interface {
	SaveWithDelivery(ctx context.Context, job *jobs.Job, deliver bool) error
	SaveBatchWithDelivery(ctx context.Context, batch []*jobs.Job, deliveryIDs map[string]bool) error
	ListPendingDeliveries(ctx context.Context, before time.Time, limit int) ([]string, error)
	CountPendingDeliveries(ctx context.Context) (int64, error)
	MarkDeliveryConfirmed(ctx context.Context, jobID string) error
}

// ClientRecord represents a registered tenant in the system.
type ClientRecord struct {
	TenantID  string    `json:"tenant_id"`
	CreatedAt time.Time `json:"created_at"`
}

// ErrJobNotFound is returned when a job ID does not exist in the store.
var ErrJobNotFound = fmt.Errorf("job not found")

// ErrClientNotFound is returned when an API key hash is not found.
var ErrClientNotFound = fmt.Errorf("client not found")

// ─── In-Memory Store ──────────────────────────────────────────────────────────

// InMemoryStore is a goroutine-safe, map-backed Store.
// Use it for local development, integration tests, and as a drop-in mock.
type InMemoryStore struct {
	mu       sync.RWMutex
	data     map[string]*jobs.Job
	dlq      map[string]*jobs.Job
	clients  map[string]string // apiKeyHash -> tenantID
	delivery map[string]time.Time
}

// NewInMemoryStore returns an initialised InMemoryStore.
func NewInMemoryStore() *InMemoryStore {
	return &InMemoryStore{
		data:     make(map[string]*jobs.Job),
		dlq:      make(map[string]*jobs.Job),
		clients:  make(map[string]string),
		delivery: make(map[string]time.Time),
	}
}

// Save adds or replaces the job record. Stores a shallow copy to prevent
// accidental mutation of the caller's pointer.
func (s *InMemoryStore) SaveBatch(ctx context.Context, batch []*jobs.Job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, job := range batch {
		s.data[job.ID] = job
	}
	return nil
}

func (s *InMemoryStore) Save(_ context.Context, job *jobs.Job) error {
	if job == nil {
		return fmt.Errorf("store: cannot save nil job")
	}
	copy := *job // shallow copy — Payload map is shared but that's acceptable here
	s.mu.Lock()
	s.data[job.ID] = &copy
	s.mu.Unlock()
	return nil
}

// GetByID returns a copy of the stored job so callers cannot mutate store state.
func (s *InMemoryStore) GetByID(_ context.Context, id string) (*jobs.Job, error) {
	s.mu.RLock()
	stored, ok := s.data[id]
	s.mu.RUnlock()

	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrJobNotFound, id)
	}
	copy := *stored
	return &copy, nil
}

// UpdateStatus mutates only the Status and ProcessedBy field of an existing job record.
func (s *InMemoryStore) UpdateStatus(_ context.Context, id string, status jobs.JobStatus, workerID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	job, ok := s.data[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrJobNotFound, id)
	}
	job.Status = status
	job.ProcessedBy = workerID
	return nil
}

// UpdateProgress sets the progress percentage for an in-flight job.
func (s *InMemoryStore) UpdateProgress(_ context.Context, id string, progress float64) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	job, ok := s.data[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrJobNotFound, id)
	}
	job.Progress = progress
	job.UpdatedAt = time.Now().UTC()
	return nil
}

// UpdateResult mutates Status, ProcessedBy and Result fields.
func (s *InMemoryStore) UpdateResult(_ context.Context, id string, status jobs.JobStatus, workerID string, result interface{}) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	job, ok := s.data[id]
	if !ok {
		return fmt.Errorf("%w: %s", ErrJobNotFound, id)
	}
	job.Status = status
	job.ProcessedBy = workerID
	job.Result = result
	job.UpdatedAt = time.Now().UTC()
	return nil
}

func (s *InMemoryStore) GetByWorkerAndStatus(_ context.Context, workerID string, status jobs.JobStatus) ([]*jobs.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var results []*jobs.Job
	for _, j := range s.data {
		if j.ProcessedBy == workerID && j.Status == status {
			copy := *j
			results = append(results, &copy)
		}
	}
	return results, nil
}

func (s *InMemoryStore) Enqueue(ctx context.Context, job *jobs.Job) error {
	return s.Save(ctx, job)
}

func (s *InMemoryStore) Dequeue(ctx context.Context, tenantID string, shardKey string) (*jobs.Job, error) {
	return nil, fmt.Errorf("InMemoryStore.Dequeue is not implemented; use RedisQueue which owns the dequeue/priority LUA script logic")
}

func (s *InMemoryStore) Heartbeat(ctx context.Context, jobID string) error {
	return nil
}

func (s *InMemoryStore) Complete(ctx context.Context, jobID string, result interface{}) error {
	return s.UpdateResult(ctx, jobID, jobs.StatusCompleted, "", result)
}

func (s *InMemoryStore) Fail(ctx context.Context, jobID string, err error, requeue bool) error {
	status := jobs.StatusFailed
	if requeue {
		status = jobs.StatusPending
	}
	return s.UpdateResult(ctx, jobID, status, "", err.Error())
}

func (s *InMemoryStore) ListJobs(ctx context.Context, tenantID string, status string, typeStr string, limit, offset int) ([]*jobs.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var results []*jobs.Job
	for _, j := range s.data {
		if (tenantID == "" || j.TenantID == tenantID) &&
			(status == "" || string(j.Status) == status) &&
			(typeStr == "" || j.Type == typeStr) {
			copy := *j
			results = append(results, &copy)
		}
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].CreatedAt.After(results[j].CreatedAt)
	})

	if offset < 0 {
		offset = 0
	}
	if limit <= 0 {
		limit = len(results)
	}
	if offset >= len(results) {
		return []*jobs.Job{}, nil
	}

	end := offset + limit
	if end > len(results) {
		end = len(results)
	}

	return results[offset:end], nil
}

func (s *InMemoryStore) SearchJobs(ctx context.Context, filter JobFilter) ([]*jobs.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var results []*jobs.Job
	for _, j := range s.data {
		if !matchesJobFilter(j, filter) {
			continue
		}
		copy := *j
		results = append(results, &copy)
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].CreatedAt.After(results[j].CreatedAt)
	})

	if filter.Limit <= 0 {
		filter.Limit = 20
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	if filter.Offset >= len(results) {
		return []*jobs.Job{}, nil
	}
	end := filter.Offset + filter.Limit
	if end > len(results) {
		end = len(results)
	}
	return results[filter.Offset:end], nil
}

func (s *InMemoryStore) CountJobs(_ context.Context, filter JobFilter) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var count int64
	for _, j := range s.data {
		if matchesJobFilter(j, filter) {
			count++
		}
	}
	return count, nil
}

func matchesJobFilter(j *jobs.Job, filter JobFilter) bool {
	if filter.TenantID != "" && j.TenantID != filter.TenantID {
		return false
	}
	if filter.Status != "" && string(j.Status) != filter.Status {
		return false
	}
	if filter.Type != "" && j.Type != filter.Type {
		return false
	}
	if filter.LabelKey != "" {
		v, ok := j.Labels[filter.LabelKey]
		if !ok || (filter.LabelValue != "" && v != filter.LabelValue) {
			return false
		}
	}
	if !filter.CreatedAfter.IsZero() && j.CreatedAt.Before(filter.CreatedAfter) {
		return false
	}
	if !filter.CreatedBefore.IsZero() && j.CreatedAt.After(filter.CreatedBefore) {
		return false
	}
	if filter.SearchQuery != "" {
		query := strings.ToLower(filter.SearchQuery)
		payload, _ := json.Marshal(j.Payload)
		history, _ := json.Marshal(j.ErrorHistory)
		if !strings.Contains(strings.ToLower(j.ID), query) &&
			!strings.Contains(strings.ToLower(j.Type), query) &&
			!strings.Contains(strings.ToLower(string(payload)), query) &&
			!strings.Contains(strings.ToLower(string(history)), query) {
			return false
		}
	}
	return true
}

func (s *InMemoryStore) RecoverOrphans(ctx context.Context, timeout time.Duration) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cutoff := time.Now().Add(-timeout)
	var count int64
	for _, j := range s.data {
		if j.Status == jobs.StatusProcessing && j.UpdatedAt.Before(cutoff) {
			j.Status = jobs.StatusPending
			j.ProcessedBy = ""
			count++
		}
	}
	return count, nil
}

func (s *InMemoryStore) DeleteJob(_ context.Context, jobID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.data, jobID)
	return nil
}

func (s *InMemoryStore) DeleteJobsBefore(_ context.Context, tenantID, status, jobType string, before time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var count int64
	for id, j := range s.data {
		if (tenantID == "" || j.TenantID == tenantID) &&
			(status == "" || string(j.Status) == status) &&
			(jobType == "" || j.Type == jobType) &&
			j.CreatedAt.Before(before) {
			delete(s.data, id)
			count++
		}
	}
	return count, nil
}

func (s *InMemoryStore) IsDedupKeyTaken(_ context.Context, dedupKey, tenantID string) (bool, error) {
	if dedupKey == "" {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, j := range s.data {
		if j.DedupKey == dedupKey && j.TenantID == tenantID {
			return true, nil
		}
	}
	return false, nil
}

func (s *InMemoryStore) GetReadyDAGJobs(ctx context.Context, limit int) ([]*jobs.Job, error) {
	return nil, nil
}
func (s *InMemoryStore) GetDependentJobs(ctx context.Context, parentID string) ([]*jobs.Job, error) {
	return nil, nil
}

func (s *InMemoryStore) GetByIDs(_ context.Context, ids []string) ([]*jobs.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*jobs.Job, 0, len(ids))
	for _, id := range ids {
		if j, ok := s.data[id]; ok {
			out = append(out, j)
		}
	}
	return out, nil
}

func (s *InMemoryStore) GetQueueLengths(_ context.Context) (map[string]map[string]int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	results := make(map[string]map[string]int64)
	for _, j := range s.data {
		if j.Status == jobs.StatusPending {
			if results[j.Type] == nil {
				results[j.Type] = make(map[string]int64)
			}
			results[j.Type][j.TenantID]++
		}
	}
	return results, nil
}

func (s *InMemoryStore) RegisterClient(_ context.Context, tenantID, apiKeyHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clients[apiKeyHash] = tenantID
	return nil
}

func (s *InMemoryStore) VerifyClient(_ context.Context, apiKeyHash string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tenantID, ok := s.clients[apiKeyHash]
	if !ok {
		return "", ErrClientNotFound
	}
	return tenantID, nil
}

func (s *InMemoryStore) ListClients(_ context.Context) ([]*ClientRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	// Deduplicate tenants
	seen := make(map[string]bool)
	var out []*ClientRecord
	for _, tenantID := range s.clients {
		if !seen[tenantID] {
			seen[tenantID] = true
			out = append(out, &ClientRecord{
				TenantID:  tenantID,
				CreatedAt: time.Now(), // InMemory doesn't track creation time
			})
		}
	}
	return out, nil
}

func (s *InMemoryStore) RevokeClient(_ context.Context, tenantID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for hash, tid := range s.clients {
		if tid == tenantID {
			delete(s.clients, hash)
		}
	}
	return nil
}

// ─── Redis Store ──────────────────────────────────────────────────────────────

const jobStoreKey = "task_queue:store:jobs"
const dlqStoreKey = "task_queue:store:dlq"
const queueLengthsKey = "task_queue:stats:queue_lengths"

// RedisStore persists job records as JSON in a Redis Hash.
// This allows multiple distributed instances to share a consistent view of job states.
type RedisStore struct {
	client redis.UniversalClient
}

// NewRedisStore creates a RedisStore.
func NewRedisStore(client redis.UniversalClient) *RedisStore {
	return &RedisStore{client: client}
}

func (s *RedisStore) incrementQueueLength(ctx context.Context, jobType, tenantID string, delta int64) error {
	if jobType == "" && tenantID == "" {
		return nil
	}
	field := jobType + "\x00" + tenantID
	return s.client.HIncrBy(ctx, queueLengthsKey, field, delta).Err()
}

func (s *RedisStore) decrementQueueLength(ctx context.Context, jobType, tenantID string, delta int64) error {
	if jobType == "" && tenantID == "" {
		return nil
	}
	field := jobType + "\x00" + tenantID
	newVal, err := s.client.HIncrBy(ctx, queueLengthsKey, field, -delta).Result()
	if err == nil && newVal <= 0 {
		_ = s.client.HDel(ctx, queueLengthsKey, field).Err()
	}
	return err
}

func (s *RedisStore) SaveBatch(ctx context.Context, batch []*jobs.Job) error {
	if len(batch) == 0 {
		return nil
	}
	pipe := s.client.Pipeline()
	for _, job := range batch {
		data, err := json.Marshal(job)
		if err != nil {
			return err
		}
		pipe.HSet(ctx, jobStoreKey, job.ID, string(data))
		if job.Status == jobs.StatusPending {
			field := job.Type + "\x00" + job.TenantID
			pipe.HIncrBy(ctx, queueLengthsKey, field, 1)
		}
	}
	_, err := pipe.Exec(ctx)
	return err
}

func (s *RedisStore) Save(ctx context.Context, job *jobs.Job) error {
	payload, err := json.Marshal(job)
	if err != nil {
		return fmt.Errorf("redis_store: failed to marshal job: %w", err)
	}

	var oldStatus jobs.JobStatus
	var oldType, oldTenant string
	if oldVal, err := s.client.HGet(ctx, jobStoreKey, job.ID).Result(); err == nil {
		var oldJob jobs.Job
		if err := json.Unmarshal([]byte(oldVal), &oldJob); err == nil {
			oldStatus = oldJob.Status
			oldType = oldJob.Type
			oldTenant = oldJob.TenantID
		}
	}

	if err := s.client.HSet(ctx, jobStoreKey, job.ID, payload).Err(); err != nil {
		return fmt.Errorf("redis_store: failed to save job %s: %w", job.ID, err)
	}

	if oldStatus == jobs.StatusPending && (job.Status != jobs.StatusPending || job.Type != oldType || job.TenantID != oldTenant) {
		_ = s.decrementQueueLength(ctx, oldType, oldTenant, 1)
	}
	if job.Status == jobs.StatusPending && (oldStatus != jobs.StatusPending || job.Type != oldType || job.TenantID != oldTenant) {
		_ = s.incrementQueueLength(ctx, job.Type, job.TenantID, 1)
	}

	return nil
}

func (s *RedisStore) GetByID(ctx context.Context, id string) (*jobs.Job, error) {
	val, err := s.client.HGet(ctx, jobStoreKey, id).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, fmt.Errorf("%w: %s", ErrJobNotFound, id)
		}
		return nil, fmt.Errorf("redis_store: HGET failed: %w", err)
	}

	var job jobs.Job
	if err := json.Unmarshal([]byte(val), &job); err != nil {
		return nil, fmt.Errorf("redis_store: failed to unmarshal job: %w", err)
	}

	return &job, nil
}

func (s *RedisStore) UpdateStatus(ctx context.Context, id string, status jobs.JobStatus, workerID string) error {
	// We need to fetch, mutate, and save because we store the whole object as JSON.
	// For high scale, we'd store fields individually or use a Lua script.
	val, err := s.client.HGet(ctx, jobStoreKey, id).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return fmt.Errorf("%w: %s", ErrJobNotFound, id)
		}
		return fmt.Errorf("redis_store: HGET failed: %w", err)
	}

	var job jobs.Job
	if err := json.Unmarshal([]byte(val), &job); err != nil {
		return fmt.Errorf("redis_store: failed to unmarshal job: %w", err)
	}

	oldStatus := job.Status
	job.Status = status
	job.ProcessedBy = workerID
	job.UpdatedAt = time.Now().UTC()

	updated, err := json.Marshal(&job)
	if err != nil {
		return fmt.Errorf("redis_store: failed to marshal updated job: %w", err)
	}

	if err := s.client.HSet(ctx, jobStoreKey, id, updated).Err(); err != nil {
		return fmt.Errorf("redis_store: failed to update job status: %w", err)
	}

	if oldStatus == jobs.StatusPending && status != jobs.StatusPending {
		_ = s.decrementQueueLength(ctx, job.Type, job.TenantID, 1)
	} else if oldStatus != jobs.StatusPending && status == jobs.StatusPending {
		_ = s.incrementQueueLength(ctx, job.Type, job.TenantID, 1)
	}

	return nil
}

func (s *RedisStore) UpdateProgress(ctx context.Context, id string, progress float64) error {
	val, err := s.client.HGet(ctx, jobStoreKey, id).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return fmt.Errorf("%w: %s", ErrJobNotFound, id)
		}
		return fmt.Errorf("redis_store: HGET failed: %w", err)
	}

	var job jobs.Job
	if err := json.Unmarshal([]byte(val), &job); err != nil {
		return fmt.Errorf("redis_store: failed to unmarshal job: %w", err)
	}

	job.Progress = progress
	job.UpdatedAt = time.Now().UTC()

	updated, err := json.Marshal(&job)
	if err != nil {
		return fmt.Errorf("redis_store: failed to marshal updated job: %w", err)
	}

	return s.client.HSet(ctx, jobStoreKey, id, updated).Err()
}

func (s *RedisStore) UpdateResult(ctx context.Context, id string, status jobs.JobStatus, workerID string, result interface{}) error {
	val, err := s.client.HGet(ctx, jobStoreKey, id).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return fmt.Errorf("%w: %s", ErrJobNotFound, id)
		}
		return fmt.Errorf("redis_store: HGET failed: %w", err)
	}

	var job jobs.Job
	if err := json.Unmarshal([]byte(val), &job); err != nil {
		return fmt.Errorf("redis_store: failed to unmarshal job: %w", err)
	}

	oldStatus := job.Status
	job.Status = status
	job.ProcessedBy = workerID
	job.Result = result
	job.UpdatedAt = time.Now().UTC()

	updated, err := json.Marshal(&job)
	if err != nil {
		return fmt.Errorf("redis_store: failed to marshal updated job: %w", err)
	}

	if err := s.client.HSet(ctx, jobStoreKey, id, updated).Err(); err != nil {
		return fmt.Errorf("redis_store: failed to update job result: %w", err)
	}

	if oldStatus == jobs.StatusPending && status != jobs.StatusPending {
		_ = s.decrementQueueLength(ctx, job.Type, job.TenantID, 1)
	} else if oldStatus != jobs.StatusPending && status == jobs.StatusPending {
		_ = s.incrementQueueLength(ctx, job.Type, job.TenantID, 1)
	}

	return nil
}

func (s *RedisStore) GetByWorkerAndStatus(ctx context.Context, workerID string, status jobs.JobStatus) ([]*jobs.Job, error) {
	vals, err := s.client.HVals(ctx, jobStoreKey).Result()
	if err != nil {
		return nil, fmt.Errorf("redis_store: HVALS failed: %w", err)
	}

	var results []*jobs.Job
	for _, v := range vals {
		var j jobs.Job
		if err := json.Unmarshal([]byte(v), &j); err != nil {
			continue
		}
		if j.ProcessedBy == workerID && j.Status == status {
			results = append(results, &j)
		}
	}
	return results, nil
}

func (s *RedisStore) Enqueue(ctx context.Context, job *jobs.Job) error {
	return s.Save(ctx, job)
}

func (s *RedisStore) Dequeue(ctx context.Context, tenantID string, shardKey string) (*jobs.Job, error) {
	return nil, fmt.Errorf("redis store dequeue not implemented; use RedisQueue")
}

func (s *RedisStore) Heartbeat(ctx context.Context, jobID string) error {
	return nil
}

func (s *RedisStore) Complete(ctx context.Context, jobID string, result interface{}) error {
	return s.UpdateResult(ctx, jobID, jobs.StatusCompleted, "", result)
}

func (s *RedisStore) Fail(ctx context.Context, jobID string, err error, requeue bool) error {
	status := jobs.StatusFailed
	if requeue {
		status = jobs.StatusPending
	}
	return s.UpdateResult(ctx, jobID, status, "", err.Error())
}

func (s *RedisStore) ListJobs(ctx context.Context, tenantID string, status string, typeStr string, limit, offset int) ([]*jobs.Job, error) {
	var results []*jobs.Job
	need := limit
	skip := offset
	if need <= 0 {
		need = -1 // no limit
	}

	var cursor uint64
	for {
		keys, nextCursor, err := s.client.HScan(ctx, jobStoreKey, cursor, "*", 100).Result()
		if err != nil {
			return nil, fmt.Errorf("redis_store: HSCAN failed: %w", err)
		}
		for i := 0; i+1 < len(keys); i += 2 {
			var j jobs.Job
			if err := json.Unmarshal([]byte(keys[i+1]), &j); err != nil {
				continue
			}
			if (tenantID == "" || j.TenantID == tenantID) &&
				(status == "" || string(j.Status) == status) &&
				(typeStr == "" || j.Type == typeStr) {
				if skip > 0 {
					skip--
					continue
				}
				copy := j
				results = append(results, &copy)
				if need > 0 && len(results) >= need {
					break
				}
			}
		}
		cursor = nextCursor
		if cursor == 0 || (need > 0 && len(results) >= need) {
			break
		}
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].CreatedAt.After(results[j].CreatedAt)
	})

	return results, nil
}

func (s *RedisStore) SearchJobs(ctx context.Context, filter JobFilter) ([]*jobs.Job, error) {
	var results []*jobs.Job
	var cursor uint64
	for {
		entries, nextCursor, err := s.client.HScan(ctx, jobStoreKey, cursor, "*", 100).Result()
		if err != nil {
			return nil, fmt.Errorf("redis_store: HSCAN failed: %w", err)
		}
		for i := 0; i+1 < len(entries); i += 2 {
			var j jobs.Job
			if json.Unmarshal([]byte(entries[i+1]), &j) == nil && matchesJobFilter(&j, filter) {
				copy := j
				results = append(results, &copy)
			}
		}
		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].CreatedAt.Equal(results[j].CreatedAt) {
			return results[i].ID < results[j].ID
		}
		return results[i].CreatedAt.After(results[j].CreatedAt)
	})
	if filter.Limit <= 0 {
		filter.Limit = 20
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	if filter.Offset >= len(results) {
		return []*jobs.Job{}, nil
	}
	end := filter.Offset + filter.Limit
	if end > len(results) {
		end = len(results)
	}
	return results[filter.Offset:end], nil
}

func (s *RedisStore) CountJobs(ctx context.Context, filter JobFilter) (int64, error) {
	var count int64
	var cursor uint64
	for {
		keys, nextCursor, err := s.client.HScan(ctx, jobStoreKey, cursor, "*", 100).Result()
		if err != nil {
			return 0, fmt.Errorf("redis_store: HSCAN failed: %w", err)
		}
		for i := 0; i+1 < len(keys); i += 2 {
			var j jobs.Job
			if err := json.Unmarshal([]byte(keys[i+1]), &j); err != nil {
				continue
			}
			if matchesJobFilter(&j, filter) {
				count++
			}
		}
		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}
	return count, nil
}

func (s *RedisStore) RecoverOrphans(ctx context.Context, timeout time.Duration) (int64, error) {
	vals, err := s.client.HVals(ctx, jobStoreKey).Result()
	if err != nil {
		return 0, fmt.Errorf("redis_store: HVALS failed: %w", err)
	}

	cutoff := time.Now().Add(-timeout)
	var count int64
	for _, v := range vals {
		var j jobs.Job
		if err := json.Unmarshal([]byte(v), &j); err != nil {
			continue
		}
		if j.Status == jobs.StatusProcessing && j.UpdatedAt.Before(cutoff) {
			j.Status = jobs.StatusPending
			j.ProcessedBy = ""
			payload, err := json.Marshal(j)
			if err != nil {
				continue
			}
			if err := s.client.HSet(ctx, jobStoreKey, j.ID, payload).Err(); err == nil {
				count++
			}
		}
	}
	return count, nil
}

func (s *RedisStore) DeleteJob(ctx context.Context, jobID string) error {
	if val, err := s.client.HGet(ctx, jobStoreKey, jobID).Result(); err == nil {
		var j jobs.Job
		if err := json.Unmarshal([]byte(val), &j); err == nil && j.Status == jobs.StatusPending {
			_ = s.decrementQueueLength(ctx, j.Type, j.TenantID, 1)
		}
	}
	return s.client.HDel(ctx, jobStoreKey, jobID).Err()
}

func (s *RedisStore) DeleteJobsBefore(ctx context.Context, tenantID, status, jobType string, before time.Time) (int64, error) {
	var cursor uint64
	var count int64
	for {
		keys, nextCursor, err := s.client.HScan(ctx, jobStoreKey, cursor, "*", 100).Result()
		if err != nil {
			return count, err
		}
		for i := 0; i+1 < len(keys); i += 2 {
			id := keys[i]
			if id == "" {
				continue
			}
			var j jobs.Job
			if err := json.Unmarshal([]byte(keys[i+1]), &j); err != nil {
				continue
			}
			if (tenantID == "" || j.TenantID == tenantID) &&
				(status == "" || string(j.Status) == status) &&
				(jobType == "" || j.Type == jobType) &&
				j.CreatedAt.Before(before) {
				if j.Status == jobs.StatusPending {
					_ = s.decrementQueueLength(ctx, j.Type, j.TenantID, 1)
				}
				s.client.HDel(ctx, jobStoreKey, id)
				count++
			}
		}
		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}
	return count, nil
}

func (s *RedisStore) IsDedupKeyTaken(ctx context.Context, dedupKey, tenantID string) (bool, error) {
	if dedupKey == "" {
		return false, nil
	}
	// Use a Redis string key with TTL for dedup keys.
	key := fmt.Sprintf("dedup:%s:%s", tenantID, dedupKey)
	// SETNX returns true if the key was set (i.e. did not exist previously).
	// If set == true, the key was available and has now been claimed, so it was NOT taken.
	// If set == false, the key already existed, so it IS taken (duplicate).
	set, err := s.client.SetNX(ctx, key, "1", dedupKeyTTL).Result()
	if err != nil {
		return false, fmt.Errorf("redis_store: SetNX failed for dedup key %s: %w", key, err)
	}
	return !set, nil
}

func (s *RedisStore) GetByIDs(ctx context.Context, ids []string) ([]*jobs.Job, error) {
	vals, err := s.client.HMGet(ctx, jobStoreKey, ids...).Result()
	if err != nil {
		return nil, fmt.Errorf("redis_store: HMGET failed: %w", err)
	}
	out := make([]*jobs.Job, 0, len(ids))
	for _, v := range vals {
		if v == nil {
			continue
		}
		str, ok := v.(string)
		if !ok {
			continue
		}
		var j jobs.Job
		if err := json.Unmarshal([]byte(str), &j); err != nil {
			continue
		}
		out = append(out, &j)
	}
	return out, nil
}

func (s *RedisStore) GetReadyDAGJobs(ctx context.Context, limit int) ([]*jobs.Job, error) {
	if limit <= 0 {
		limit = 100
	}
	vals, err := s.client.HVals(ctx, jobStoreKey).Result()
	if err != nil {
		return nil, fmt.Errorf("redis_store: list DAG jobs: %w", err)
	}
	var ready []*jobs.Job
	for _, raw := range vals {
		var job jobs.Job
		if json.Unmarshal([]byte(raw), &job) != nil || job.Status != jobs.StatusPending || len(job.Dependencies) == 0 || job.Paused || job.RunAt.After(time.Now()) {
			continue
		}
		ok, err := s.dependenciesComplete(ctx, job.Dependencies)
		if err != nil {
			return nil, err
		}
		if ok {
			ready = append(ready, &job)
		}
	}
	sort.Slice(ready, func(i, j int) bool { return ready[i].CreatedAt.Before(ready[j].CreatedAt) })
	if len(ready) > limit {
		ready = ready[:limit]
	}
	return ready, nil
}

func (s *RedisStore) GetDependentJobs(ctx context.Context, parentID string) ([]*jobs.Job, error) {
	vals, err := s.client.HVals(ctx, jobStoreKey).Result()
	if err != nil {
		return nil, fmt.Errorf("redis_store: list dependent jobs: %w", err)
	}
	var dependents []*jobs.Job
	for _, raw := range vals {
		var job jobs.Job
		if json.Unmarshal([]byte(raw), &job) != nil || job.Status != jobs.StatusPending {
			continue
		}
		for _, depID := range job.Dependencies {
			if depID == parentID {
				dependents = append(dependents, &job)
				break
			}
		}
	}
	return dependents, nil
}

func (s *RedisStore) dependenciesComplete(ctx context.Context, ids []string) (bool, error) {
	deps, err := s.GetByIDs(ctx, ids)
	if err != nil {
		return false, err
	}
	if len(deps) != len(ids) {
		return false, nil
	}
	for _, dep := range deps {
		if dep.Status != jobs.StatusCompleted {
			return false, nil
		}
	}
	return true, nil
}

func (s *RedisStore) GetQueueLengths(ctx context.Context) (map[string]map[string]int64, error) {
	counts, err := s.client.HGetAll(ctx, queueLengthsKey).Result()
	if err != nil {
		return nil, fmt.Errorf("redis_store: HGETALL failed: %w", err)
	}

	results := make(map[string]map[string]int64)
	for field, valStr := range counts {
		parts := strings.SplitN(field, "\x00", 2)
		if len(parts) != 2 {
			continue
		}
		count, err := strconv.ParseInt(valStr, 10, 64)
		if err != nil || count <= 0 {
			continue
		}
		jobType, tenantID := parts[0], parts[1]
		if results[jobType] == nil {
			results[jobType] = make(map[string]int64)
		}
		results[jobType][tenantID] = count
	}

	return results, nil
}

func (s *RedisStore) RegisterClient(ctx context.Context, tenantID, apiKeyHash string) error {
	key := fmt.Sprintf("task_queue:clients:%s", apiKeyHash)
	err := s.client.Set(ctx, key, tenantID, 0).Err()
	if err != nil {
		return fmt.Errorf("redis_store: failed to register client: %w", err)
	}
	return nil
}

func (s *RedisStore) VerifyClient(ctx context.Context, apiKeyHash string) (string, error) {
	key := fmt.Sprintf("task_queue:clients:%s", apiKeyHash)
	tenantID, err := s.client.Get(ctx, key).Result()
	if err == redis.Nil {
		return "", ErrClientNotFound
	}
	if err != nil {
		return "", fmt.Errorf("redis_store: failed to verify client: %w", err)
	}
	return tenantID, nil
}

func (s *RedisStore) ListClients(ctx context.Context) ([]*ClientRecord, error) {
	var keys []string
	var cursor uint64
	for {
		var batch []string
		var err error
		batch, cursor, err = s.client.Scan(ctx, cursor, "task_queue:clients:*", 100).Result()
		if err != nil {
			return nil, fmt.Errorf("redis_store: failed to scan clients: %w", err)
		}
		keys = append(keys, batch...)
		if cursor == 0 {
			break
		}
	}

	if len(keys) == 0 {
		return []*ClientRecord{}, nil
	}

	vals, err := s.client.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, fmt.Errorf("redis_store: failed to mget clients: %w", err)
	}

	seen := make(map[string]bool)
	var out []*ClientRecord
	for _, v := range vals {
		if v == nil {
			continue
		}
		tenantID := v.(string)
		if !seen[tenantID] {
			seen[tenantID] = true
			out = append(out, &ClientRecord{
				TenantID:  tenantID,
				CreatedAt: time.Now(), // Redis schema doesn't track creation time natively
			})
		}
	}

	return out, nil
}

func (s *RedisStore) RevokeClient(ctx context.Context, tenantID string) error {
	var cursor uint64
	for {
		batch, next, err := s.client.Scan(ctx, cursor, "task_queue:clients:*", 100).Result()
		if err != nil {
			return fmt.Errorf("redis_store: scan clients: %w", err)
		}
		for _, key := range batch {
			val, err := s.client.Get(ctx, key).Result()
			if err != nil {
				continue
			}
			if val == tenantID {
				_ = s.client.Del(ctx, key).Err()
			}
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return nil
}

// ArchiveOldJobs removes jobs from memory that are finalized and older than cutoff.
func (s *InMemoryStore) ArchiveOldJobs(ctx context.Context, cutoff time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var purged int64
	for id, job := range s.data {
		if (job.Status == jobs.StatusCompleted || job.Status == jobs.StatusFailed || job.Status == jobs.StatusCancelled) && job.UpdatedAt.Before(cutoff) {
			delete(s.data, id)
			purged++
		}
	}
	return purged, nil
}

// ArchiveOldJobs purges jobs from Redis that are finalized and older than cutoff to save RAM.
func (s *RedisStore) ArchiveOldJobs(ctx context.Context, cutoff time.Time) (int64, error) {
	// For Redis, archiving means deleting old hashes to reclaim memory.
	// Since jobs are stored in a single HASH, we must fetch and inspect them.
	// In a real prod environment with Redis, we'd use TTLs, but we'll simulate it here.
	all, err := s.client.HGetAll(ctx, jobStoreKey).Result()
	if err != nil {
		return 0, err
	}

	var toPurge []string
	for id, raw := range all {
		var partial struct {
			Status    jobs.JobStatus `json:"status"`
			UpdatedAt time.Time      `json:"updated_at"`
		}
		if err := json.Unmarshal([]byte(raw), &partial); err != nil {
			continue // Skip corrupted
		}
		if (partial.Status == jobs.StatusCompleted || partial.Status == jobs.StatusFailed || partial.Status == jobs.StatusCancelled) && partial.UpdatedAt.Before(cutoff) {
			toPurge = append(toPurge, id)
		}
	}

	if len(toPurge) == 0 {
		return 0, nil
	}

	// Purge in batches if necessary, but here we just pass the slice
	pipe := s.client.Pipeline()
	pipe.HDel(ctx, jobStoreKey, toPurge...)
	if _, err := pipe.Exec(ctx); err != nil {
		return 0, err
	}

	return int64(len(toPurge)), nil
}

// ── DLQ (RedisStore) ──
func (s *RedisStore) MoveToDLQ(ctx context.Context, jobID string, reason string) error {
	if jobID == "" {
		return fmt.Errorf("redis_store: jobID must not be empty")
	}

	val, err := s.client.HGet(ctx, jobStoreKey, jobID).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			// Check if already in DLQ (idempotency)
			exists, errCheck := s.client.HExists(ctx, dlqStoreKey, jobID).Result()
			if errCheck == nil && exists {
				return nil
			}
			return fmt.Errorf("%w: %s", ErrJobNotFound, jobID)
		}
		return fmt.Errorf("redis_store: HGet failed for job %s: %w", jobID, err)
	}

	var job jobs.Job
	if err := json.Unmarshal([]byte(val), &job); err != nil {
		return fmt.Errorf("redis_store: failed to unmarshal job %s: %w", jobID, err)
	}

	oldStatus := job.Status
	job.Status = jobs.StatusFailed
	job.UpdatedAt = time.Now().UTC()
	if reason != "" {
		if job.Payload == nil {
			job.Payload = make(map[string]interface{})
		}
		job.Payload["_error_reason"] = reason
		job.ErrorHistory = append(job.ErrorHistory, jobs.AttemptError{
			Error:     reason,
			Timestamp: job.UpdatedAt,
			Attempt:   job.Retries,
		})
	}

	data, err := json.Marshal(&job)
	if err != nil {
		return fmt.Errorf("redis_store: failed to marshal dlq job %s: %w", jobID, err)
	}

	pipe := s.client.TxPipeline()
	pipe.HDel(ctx, jobStoreKey, jobID)
	pipe.HSet(ctx, dlqStoreKey, jobID, data)
	if _, err := pipe.Exec(ctx); err != nil {
		return fmt.Errorf("redis_store: MoveToDLQ pipeline failed for job %s: %w", jobID, err)
	}
	if oldStatus == jobs.StatusPending {
		_ = s.decrementQueueLength(ctx, job.Type, job.TenantID, 1)
	}
	return nil
}

type dlqJobHeap []*jobs.Job

func (h dlqJobHeap) Len() int { return len(h) }
func (h dlqJobHeap) Less(i, j int) bool {
	if h[i].CreatedAt.Equal(h[j].CreatedAt) {
		return h[i].ID < h[j].ID
	}
	return h[i].CreatedAt.Before(h[j].CreatedAt) // oldest at root
}
func (h dlqJobHeap) Swap(i, j int) { h[i], h[j] = h[j], h[i] }

func (h *dlqJobHeap) Push(x interface{}) {
	*h = append(*h, x.(*jobs.Job))
}

func (h *dlqJobHeap) Pop() interface{} {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[0 : n-1]
	return x
}

type dlqFilterFields struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	TenantID  string    `json:"tenant_id"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *RedisStore) ListDLQ(ctx context.Context, tenantID, jobType string, limit, offset int) ([]*jobs.Job, error) {
	targetCount := limit + offset
	h := &dlqJobHeap{}
	heap.Init(h)

	var filteredUnlimited []*jobs.Job
	var cursor uint64

	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		items, nextCursor, err := s.client.HScan(ctx, dlqStoreKey, cursor, "", 250).Result()
		if err != nil {
			return nil, fmt.Errorf("redis_store: ListDLQ failed: %w", err)
		}

		for i := 0; i < len(items); i += 2 {
			val := items[i+1]
			var ff dlqFilterFields
			if err := json.Unmarshal([]byte(val), &ff); err != nil {
				continue
			}

			if (tenantID == "" || ff.TenantID == tenantID) && (jobType == "" || ff.Type == jobType) {
				if limit <= 0 {
					var j jobs.Job
					if err := json.Unmarshal([]byte(val), &j); err == nil {
						filteredUnlimited = append(filteredUnlimited, &j)
					}
					continue
				}

				if h.Len() < targetCount {
					var j jobs.Job
					if err := json.Unmarshal([]byte(val), &j); err == nil {
						heap.Push(h, &j)
					}
				} else if ff.CreatedAt.After((*h)[0].CreatedAt) ||
					(ff.CreatedAt.Equal((*h)[0].CreatedAt) && ff.ID > (*h)[0].ID) {
					var j jobs.Job
					if err := json.Unmarshal([]byte(val), &j); err == nil {
						(*h)[0] = &j
						heap.Fix(h, 0)
					}
				}
			}
		}

		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}

	var candidates []*jobs.Job
	if limit <= 0 {
		candidates = filteredUnlimited
	} else {
		candidates = *h
	}

	// Sort newest-first by CreatedAt to match PostgreSQL: ORDER BY created_at DESC
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].CreatedAt.Equal(candidates[j].CreatedAt) {
			return candidates[i].ID > candidates[j].ID
		}
		return candidates[i].CreatedAt.After(candidates[j].CreatedAt)
	})

	if offset >= len(candidates) {
		return []*jobs.Job{}, nil
	}
	candidates = candidates[offset:]
	if limit > 0 && len(candidates) > limit {
		candidates = candidates[:limit]
	}

	return candidates, nil
}

func (s *RedisStore) CountDLQ(ctx context.Context, tenantID, jobType string) (int64, error) {
	if tenantID == "" && jobType == "" {
		return s.client.HLen(ctx, dlqStoreKey).Result()
	}

	var count int64
	var cursor uint64

	for {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}

		items, nextCursor, err := s.client.HScan(ctx, dlqStoreKey, cursor, "", 250).Result()
		if err != nil {
			return 0, fmt.Errorf("redis_store: CountDLQ failed: %w", err)
		}

		for i := 0; i < len(items); i += 2 {
			val := items[i+1]
			var ff dlqFilterFields
			if err := json.Unmarshal([]byte(val), &ff); err != nil {
				continue
			}
			if (tenantID == "" || ff.TenantID == tenantID) && (jobType == "" || ff.Type == jobType) {
				count++
			}
		}

		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}

	return count, nil
}

func (s *RedisStore) DeleteDLQBefore(ctx context.Context, tenantID, jobType string, before time.Time) (int64, error) {
	var totalDeleted int64
	var cursor uint64
	var batch []string

	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		n, err := s.client.HDel(ctx, dlqStoreKey, batch...).Result()
		if err != nil {
			return fmt.Errorf("redis_store: HDel in DeleteDLQBefore failed: %w", err)
		}
		totalDeleted += n
		batch = batch[:0]
		return nil
	}

	for {
		if ctx.Err() != nil {
			return totalDeleted, ctx.Err()
		}

		items, nextCursor, err := s.client.HScan(ctx, dlqStoreKey, cursor, "", 250).Result()
		if err != nil {
			return 0, fmt.Errorf("redis_store: DeleteDLQBefore failed: %w", err)
		}

		for i := 0; i < len(items); i += 2 {
			id := items[i]
			val := items[i+1]

			var ff dlqFilterFields
			if err := json.Unmarshal([]byte(val), &ff); err != nil {
				continue
			}

			if (tenantID == "" || ff.TenantID == tenantID) &&
				(jobType == "" || ff.Type == jobType) &&
				ff.UpdatedAt.Before(before) {
				batch = append(batch, id)
				if len(batch) >= 250 {
					if err := flush(); err != nil {
						return totalDeleted, err
					}
				}
			}
		}

		cursor = nextCursor
		if cursor == 0 {
			break
		}
	}

	if err := flush(); err != nil {
		return totalDeleted, err
	}

	return totalDeleted, nil
}

func (s *RedisStore) GetFromDLQ(ctx context.Context, jobID string) (*jobs.Job, error) {
	if jobID == "" {
		return nil, fmt.Errorf("redis_store: jobID must not be empty")
	}

	val, err := s.client.HGet(ctx, dlqStoreKey, jobID).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, fmt.Errorf("%w: %s", ErrJobNotFound, jobID)
		}
		return nil, fmt.Errorf("redis_store: HGet from DLQ failed for job %s: %w", jobID, err)
	}

	var job jobs.Job
	if err := json.Unmarshal([]byte(val), &job); err != nil {
		return nil, fmt.Errorf("redis_store: failed to unmarshal DLQ job %s: %w", jobID, err)
	}
	return &job, nil
}

func (s *RedisStore) DeleteFromDLQ(ctx context.Context, jobID string) error {
	if jobID == "" {
		return fmt.Errorf("redis_store: jobID must not be empty")
	}

	n, err := s.client.HDel(ctx, dlqStoreKey, jobID).Result()
	if err != nil {
		return fmt.Errorf("redis_store: HDel DLQ failed for job %s: %w", jobID, err)
	}
	if n == 0 {
		return fmt.Errorf("%w: %s", ErrJobNotFound, jobID)
	}
	return nil
}

// ── DLQ (InMemoryStore) ──
func (s *InMemoryStore) MoveToDLQ(ctx context.Context, jobID string, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.data[jobID]
	if !ok {
		return ErrJobNotFound
	}
	delete(s.data, jobID)
	s.dlq[jobID] = j
	return nil
}
func (s *InMemoryStore) ListDLQ(ctx context.Context, tenantID, jobType string, limit, offset int) ([]*jobs.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var res []*jobs.Job
	for _, j := range s.dlq {
		if (tenantID == "" || j.TenantID == tenantID) && (jobType == "" || j.Type == jobType) {
			res = append(res, j)
		}
	}
	return res, nil
}
func (s *InMemoryStore) CountDLQ(ctx context.Context, tenantID, jobType string) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := int64(0)
	for _, j := range s.dlq {
		if (tenantID == "" || j.TenantID == tenantID) && (jobType == "" || j.Type == jobType) {
			c++
		}
	}
	return c, nil
}
func (s *InMemoryStore) DeleteDLQBefore(ctx context.Context, tenantID, jobType string, before time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := int64(0)
	for id, j := range s.dlq {
		if (tenantID == "" || j.TenantID == tenantID) && (jobType == "" || j.Type == jobType) && j.UpdatedAt.Before(before) {
			delete(s.dlq, id)
			c++
		}
	}
	return c, nil
}
func (s *InMemoryStore) GetFromDLQ(ctx context.Context, jobID string) (*jobs.Job, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	j, ok := s.dlq[jobID]
	if !ok {
		return nil, ErrJobNotFound
	}
	return j, nil
}
func (s *InMemoryStore) DeleteFromDLQ(ctx context.Context, jobID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.dlq[jobID]
	if !ok {
		return ErrJobNotFound
	}
	delete(s.dlq, jobID)
	return nil
}

// AuditLog represents an administrative action for security tracking.
type AuditLog struct {
	ID         string    `json:"id"`
	Timestamp  time.Time `json:"timestamp"`
	Actor      string    `json:"actor"`
	Action     string    `json:"action"`
	TargetType string    `json:"target_type"`
	TargetID   string    `json:"target_id"`
	Details    string    `json:"details,omitempty"`
}

func (s *RedisStore) LogAuditAction(ctx context.Context, log *AuditLog) error { return nil }
func (s *RedisStore) ListAuditLogs(ctx context.Context, limit, offset int) ([]*AuditLog, error) {
	return nil, nil
}

func (s *InMemoryStore) LogAuditAction(ctx context.Context, log *AuditLog) error { return nil }
func (s *InMemoryStore) ListAuditLogs(ctx context.Context, limit, offset int) ([]*AuditLog, error) {
	return nil, nil
}
