package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"log/slog"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
	"task-queue-system/internal/api/middleware"
	apperr "task-queue-system/internal/errors"
	"task-queue-system/internal/jobs"
	"task-queue-system/internal/jobtypes"
	"task-queue-system/internal/metrics"
	"task-queue-system/internal/queue"
	"task-queue-system/internal/sse"
	"task-queue-system/internal/storage/models"
	"task-queue-system/internal/webhooks"
)

// allowedJobTypes is the set of built-in job types (test types for CI only).
var allowedJobTypes = map[string]struct{}{
	"email":          {},
	"image":          {},
	"http":           {},
	"test":           {},
	"test-success":   {},
	"test-fail":      {},
	"test-scheduled": {},
}

const defaultMaxRetries = 3

// JobService orchestrates job creation, state transitions, and coordination
// between the queue backend and the persistent datastore.
type JobService struct {
	queue        queue.Queue
	store        models.Store
	logger       *slog.Logger
	maxQueueSize int64
	webhookStore *webhooks.WebhookStore
	jobTypeStore *jobtypes.Store
	sseBroker    *sse.Broker
}

// BatchEnqueueError identifies jobs saved successfully but not confirmed in the
// active queue. They remain available for scheduler reconciliation.
type BatchEnqueueError struct {
	Failed map[int]error
}

func (e *BatchEnqueueError) Error() string { return "one or more batch jobs could not be enqueued" }

// ExistingJobError signals that return_existing resolved a duplicate key.
// The returned job is the original persisted job and was not enqueued again.
type ExistingJobError struct{}

func (*ExistingJobError) Error() string { return "existing job returned for dedup key" }

func (s *JobService) duplicateSubmission(ctx context.Context, key, tenantID, mode string) (*jobs.Job, error) {
	if mode != "return_existing" {
		return nil, apperr.NewConflict("job with this dedup_key already exists")
	}
	lookup, ok := s.store.(models.DedupLookup)
	if !ok {
		return nil, apperr.NewInternal("dedup lookup is unavailable", nil)
	}
	job, err := lookup.GetByDedupKey(ctx, key, tenantID)
	if errors.Is(err, models.ErrJobNotFound) {
		return nil, apperr.NewConflict("dedup key is reserved but its job is unavailable")
	}
	if err != nil {
		return nil, apperr.NewInternal("failed to load existing job", err)
	}
	return job, &ExistingJobError{}
}

// SetSSEBroker attaches an SSE broker for real-time job event streaming.
func (s *JobService) SetSSEBroker(b *sse.Broker) { s.sseBroker = b }

// New creates a JobService.
func New(q queue.Queue, store models.Store, logger *slog.Logger, maxQueueSize int64) *JobService {
	return &JobService{
		queue:        q,
		store:        store,
		logger:       logger,
		maxQueueSize: maxQueueSize,
	}
}

// SetWebhookStore attaches a persistent webhook store for tenant-level webhooks.
func (s *JobService) SetWebhookStore(ws *webhooks.WebhookStore) {
	s.webhookStore = ws
}

// SetJobTypeStore attaches the dynamic job type registry.
func (s *JobService) SetJobTypeStore(jts *jobtypes.Store) {
	s.jobTypeStore = jts
}

// JobTypeStore returns the job type registry, if configured.
func (s *JobService) JobTypeStore() *jobtypes.Store { return s.jobTypeStore }

func (s *JobService) isJobTypeAllowed(ctx context.Context, jobType string) bool {
	if _, ok := allowedJobTypes[jobType]; ok {
		return true
	}
	if s.jobTypeStore != nil && s.jobTypeStore.IsAllowed(ctx, jobType) {
		return true
	}
	return false
}

// Store returns the underlying models.Store.
func (s *JobService) Store() models.Store { return s.store }

func (s *JobService) deliveryOutbox() (models.DeliveryOutbox, error) {
	outbox, ok := s.store.(models.DeliveryOutbox)
	if !ok {
		return nil, fmt.Errorf("job store does not support durable delivery intents")
	}
	return outbox, nil
}

func (s *JobService) checkRateLimit(ctx context.Context, tenantID string, count int) error {
	if count == 0 {
		return nil
	}
	if limiter, ok := s.queue.(interface {
		AllowN(context.Context, string, int) (bool, error)
	}); ok {
		allowed, err := limiter.AllowN(ctx, tenantID, count)
		if err != nil {
			return apperr.NewInternal("failed to check tenant rate limit", err)
		}
		if !allowed {
			s.publishRateLimitSSE(tenantID)
			return apperr.NewTooManyRequests("tenant rate limit exceeded")
		}
		return nil
	}
	for i := 0; i < count; i++ {
		allowed, err := s.queue.IsAllowed(ctx, tenantID)
		if err != nil {
			return apperr.NewInternal("failed to check tenant rate limit", err)
		}
		if !allowed {
			s.publishRateLimitSSE(tenantID)
			return apperr.NewTooManyRequests("tenant rate limit exceeded")
		}
	}
	return nil
}

// CreateJobBatch validates all members before saving them with delivery intents.
func (s *JobService) CreateJobBatch(ctx context.Context, requests []struct {
	Type             string
	Payload          map[string]interface{}
	Labels           map[string]string
	Priority         string
	MaxRetries       int
	BackoffAlgorithm string
	BackoffJitter    string
	CronExpr         string
	RunAt            string
	CorrelationID    string
	Timeout          int
	Version          int
	TenantID         string
	Webhook          *jobs.WebhookConfig
	DedupKey         string
	Dependencies     []string
	ClientRef        string
	DependsOnRefs    []string
	ShardKey         string
	TTLSeconds       int
}) ([]*jobs.Job, error) {
	if len(requests) == 0 {
		return nil, nil
	}
	ctxTenant := middleware.TenantIDFromContext(ctx)
	if middleware.IsClientTenant(ctxTenant) {
		for _, req := range requests {
			if req.TenantID != "" && req.TenantID != ctxTenant {
				return nil, apperr.NewForbidden("access denied for tenant")
			}
		}
	}

	var batch []*jobs.Job
	now := time.Now().UTC()
	ids := make([]string, len(requests))
	tenants := make([]string, len(requests))
	refIndex := make(map[string]int, len(requests))
	for i, req := range requests {
		ids[i] = uuid.New().String()
		tenants[i] = req.TenantID
		if middleware.IsClientTenant(ctxTenant) {
			tenants[i] = ctxTenant
		}
		if req.ClientRef != "" {
			if _, exists := refIndex[req.ClientRef]; exists {
				return nil, apperr.NewInvalidArgument("duplicate client_ref in batch")
			}
			refIndex[req.ClientRef] = i
		}
	}
	graph := make([][]int, len(requests))
	for i, req := range requests {
		for _, ref := range req.DependsOnRefs {
			parent, ok := refIndex[ref]
			if !ok {
				return nil, apperr.NewInvalidArgument("unknown depends_on_refs value: " + ref)
			}
			if tenants[parent] != tenants[i] {
				return nil, apperr.NewForbidden("dependency belongs to another tenant")
			}
			if requests[parent].CronExpr != "" {
				return nil, apperr.NewInvalidArgument("cannot depend on a recurring template")
			}
			graph[i] = append(graph[i], parent)
		}
	}
	visiting := make([]uint8, len(requests))
	var visit func(int) bool
	visit = func(i int) bool {
		if visiting[i] == 1 {
			return false
		}
		if visiting[i] == 2 {
			return true
		}
		visiting[i] = 1
		for _, parent := range graph[i] {
			if !visit(parent) {
				return false
			}
		}
		visiting[i] = 2
		return true
	}
	for i := range requests {
		if !visit(i) {
			return nil, apperr.NewInvalidArgument("batch dependency graph contains a cycle")
		}
	}
	tenantCounts := make(map[string]int)
	seenDedup := make(map[string]struct{})
	deliverable := int64(0)

	for i, req := range requests {
		jobTenant := tenants[i]
		if req.TTLSeconds < 0 || (req.CronExpr != "" && req.TTLSeconds > 0) {
			return nil, apperr.NewInvalidArgument("invalid ttl_seconds for batch job")
		}
		dependencies := append([]string(nil), req.Dependencies...)
		for _, parent := range graph[i] {
			dependencies = append(dependencies, ids[parent])
		}
		if !s.isJobTypeAllowed(ctx, req.Type) {
			return nil, apperr.NewInvalidArgument(fmt.Sprintf("unsupported job type %q", req.Type))
		}
		if req.DedupKey != "" {
			key := jobTenant + "\x00" + req.DedupKey
			if _, ok := seenDedup[key]; ok {
				return nil, apperr.NewConflict("duplicate dedup_key in batch")
			}
			seenDedup[key] = struct{}{}
			taken, err := s.store.IsDedupKeyTaken(ctx, req.DedupKey, jobTenant)
			if err != nil {
				return nil, apperr.NewInternal("failed to check dedup key", err)
			}
			if taken {
				return nil, apperr.NewConflict("job with this dedup_key already exists")
			}
		}
		tenantCounts[jobTenant]++
		if len(dependencies) == 0 && req.CronExpr == "" {
			deliverable++
		}
		if len(req.Dependencies) > 0 {
			deps, err := s.store.GetByIDs(ctx, req.Dependencies)
			if err != nil {
				return nil, apperr.NewInternal("failed to validate dependencies", err)
			}
			if len(deps) != len(req.Dependencies) {
				return nil, apperr.NewInvalidArgument("one or more dependency job IDs not found")
			}
			for _, dep := range deps {
				if dep.TenantID != jobTenant {
					return nil, apperr.NewForbidden("dependency belongs to another tenant")
				}
			}
		}

		maxR := req.MaxRetries
		if maxR == 0 {
			maxR = 3
		}

		runAtTime := now
		if req.RunAt != "" {
			parsed, err := time.Parse(time.RFC3339, req.RunAt)
			if err != nil || parsed.Before(now) {
				return nil, apperr.NewInvalidArgument("invalid or past run_at timestamp")
			}
			runAtTime = parsed
		}
		status := jobs.StatusPending
		if req.CronExpr != "" {
			if len(dependencies) > 0 {
				return nil, apperr.NewInvalidArgument("recurring batch job cannot have dependencies")
			}
			parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
			sched, err := parser.Parse(req.CronExpr)
			if err != nil {
				return nil, apperr.NewInvalidArgument("invalid cron_expr")
			}
			runAtTime = sched.Next(now)
			status = jobs.StatusRecurring
		}

		j := &jobs.Job{
			ID:               ids[i],
			Type:             req.Type,
			Payload:          req.Payload,
			Status:           status,
			Priority:         jobs.JobPriority(req.Priority),
			MaxRetries:       maxR,
			BackoffAlgorithm: jobs.BackoffAlgorithm(req.BackoffAlgorithm),
			BackoffJitter:    jobs.BackoffJitter(req.BackoffJitter),
			CorrelationID:    req.CorrelationID,
			Timeout:          req.Timeout,
			Version:          req.Version,
			TenantID:         jobTenant,
			Webhook:          req.Webhook,
			DedupKey:         req.DedupKey,
			Dependencies:     dependencies,
			ShardKey:         req.ShardKey,
			CronExpr:         req.CronExpr,
			RunAt:            runAtTime,
			CreatedAt:        now,
			UpdatedAt:        now,
		}
		if j.Priority == "" {
			j.Priority = jobs.PriorityMedium
		}
		if j.BackoffAlgorithm == "" {
			j.BackoffAlgorithm = jobs.BackoffExponential
		}
		if j.BackoffJitter == "" {
			j.BackoffJitter = jobs.JitterNone
		}
		if req.TTLSeconds > 0 {
			j.ExpiresAt = now.Add(time.Duration(req.TTLSeconds) * time.Second)
		}
		if j.Timeout == 0 {
			j.Timeout = 60
		}
		if j.Version == 0 {
			j.Version = 1
		}

		batch = append(batch, j)
	}
	if s.maxQueueSize > 0 {
		count, err := s.queue.Size(ctx)
		if err != nil {
			return nil, apperr.NewInternal("failed to check queue capacity", err)
		}
		if count+deliverable > s.maxQueueSize {
			return nil, apperr.NewQueueFull()
		}
	}
	for tenantID, count := range tenantCounts {
		if err := s.checkRateLimit(ctx, tenantID, count); err != nil {
			return nil, err
		}
	}

	outbox, err := s.deliveryOutbox()
	if err != nil {
		return nil, apperr.NewInternal("failed to persist job batch", err)
	}
	deliveryIDs := make(map[string]bool, len(batch))
	for _, j := range batch {
		if len(j.Dependencies) == 0 && j.Status != jobs.StatusRecurring {
			deliveryIDs[j.ID] = true
		}
	}
	if err := outbox.SaveBatchWithDelivery(ctx, batch, deliveryIDs); err != nil {
		if strings.Contains(err.Error(), "duplicate key") || strings.Contains(err.Error(), "idx_jobs_dedup_key_unique") {
			return nil, apperr.NewConflict("job with this dedup_key already exists concurrently")
		}
		return nil, apperr.NewInternal("failed to persist job batch", err)
	}

	failed := make(map[int]error)
	for i, j := range batch {
		if !deliveryIDs[j.ID] {
			continue
		}
		if err := s.queue.Enqueue(ctx, j); err != nil {
			s.logger.Error("failed to enqueue batch member to active queue", "job_id", j.ID, "error", err)
			failed[i] = err
		} else if err := outbox.MarkDeliveryConfirmed(ctx, j.ID); err != nil {
			s.logger.Error("failed to confirm batch delivery", "job_id", j.ID, "error", err)
			failed[i] = err
		}
	}
	for _, j := range batch {
		s.publishWebhookEvent(ctx, j, "created", map[string]interface{}{"job_id": j.ID})
	}
	if len(failed) > 0 {
		return batch, &BatchEnqueueError{Failed: failed}
	}
	return batch, nil
}

func (s *JobService) CreateJob(ctx context.Context, jobType string, payload map[string]interface{}, labels map[string]string, priority string, maxRetries int, backoffAlgorithm, backoffJitter, cronExpr string, runAtStr string, correlationID string, timeout int, version int, tenantID string, webhook *jobs.WebhookConfig, dedupKey string, dependencies []string, shardKey string, ttlSeconds int) (*jobs.Job, error) {
	return s.CreateJobWithDedupMode(ctx, jobType, payload, labels, priority, maxRetries, backoffAlgorithm, backoffJitter, cronExpr, runAtStr, correlationID, timeout, version, tenantID, webhook, dedupKey, dependencies, shardKey, ttlSeconds, "reject")
}

// CreateJobWithDedupMode supports returning an existing job for a repeated key.
func (s *JobService) CreateJobWithDedupMode(ctx context.Context, jobType string, payload map[string]interface{}, labels map[string]string, priority string, maxRetries int, backoffAlgorithm, backoffJitter, cronExpr string, runAtStr string, correlationID string, timeout int, version int, tenantID string, webhook *jobs.WebhookConfig, dedupKey string, dependencies []string, shardKey string, ttlSeconds int, dedupMode string) (*jobs.Job, error) {
	mode := "reject"
	if dedupMode != "" {
		mode = dedupMode
	}
	if mode != "reject" && mode != "return_existing" {
		return nil, apperr.NewInvalidArgument("invalid dedup mode")
	}
	if mode == "return_existing" && dedupKey == "" {
		return nil, apperr.NewInvalidArgument("return_existing requires dedup_key")
	}
	if ttlSeconds < 0 || (cronExpr != "" && ttlSeconds > 0) {
		return nil, apperr.NewInvalidArgument("invalid ttl_seconds for job")
	}
	ctxTenant := middleware.TenantIDFromContext(ctx)
	if middleware.IsClientTenant(ctxTenant) {
		if tenantID != "" && tenantID != ctxTenant {
			return nil, apperr.NewForbidden("access denied for tenant")
		}
		tenantID = ctxTenant
	}

	if !s.isJobTypeAllowed(ctx, jobType) {
		return nil, apperr.NewInvalidArgument(fmt.Sprintf("unsupported job type %q", jobType))
	}
	if maxRetries <= 0 {
		maxRetries = defaultMaxRetries
	}

	// Reject duplicate submissions; workers may still execute a job again.
	if dedupKey != "" {
		taken, err := s.store.IsDedupKeyTaken(ctx, dedupKey, tenantID)
		if err != nil {
			return nil, apperr.NewInternal("failed to check dedup key", err)
		} else if taken {
			return s.duplicateSubmission(ctx, dedupKey, tenantID, mode)
		}
	}

	// ── DAG Dependency Validation ───────────────────────────────────────────
	allMet := true
	if len(dependencies) > 0 {
		deps, err := s.store.GetByIDs(ctx, dependencies)
		if err != nil {
			return nil, apperr.NewInvalidArgument("failed to validate dependencies: " + err.Error())
		}
		if len(deps) != len(dependencies) {
			return nil, apperr.NewInvalidArgument("one or more dependency job IDs not found")
		}
		// We DO NOT reject if they aren't completed yet. This allows enqueuing a full DAG at once.
		for _, dep := range deps {
			if dep.TenantID != tenantID {
				return nil, apperr.NewForbidden("dependency belongs to another tenant")
			}
			if dep.Status != jobs.StatusCompleted {
				allMet = false
				break
			}
		}
	}

	// ── Multi-tenancy Rate Limit ──────────────────────────────────────────────
	if err := s.checkRateLimit(ctx, tenantID, 1); err != nil {
		return nil, err
	}

	var runAt time.Time
	if runAtStr != "" {
		var err error
		runAt, err = time.Parse(time.RFC3339, runAtStr)
		if err != nil {
			return nil, apperr.NewInvalidArgument("invalid run_at timestamp: " + err.Error())
		}
		if runAt.Before(time.Now()) {
			return nil, apperr.NewInvalidArgument("run_at timestamp must be in the future")
		}
	}

	if s.maxQueueSize > 0 {
		count, err := s.queue.Size(ctx)
		if err != nil {
			return nil, apperr.NewInternal("failed to check queue capacity", err)
		}
		if count >= s.maxQueueSize {
			return nil, apperr.NewQueueFull()
		}
	}

	if timeout <= 0 {
		timeout = 60 // default 60s
	}

	job := jobs.NewJob(jobType, payload, labels, jobs.JobPriority(priority), maxRetries, runAt, correlationID, timeout, version, tenantID)
	job.Webhook = webhook
	job.DedupKey = dedupKey
	job.Dependencies = dependencies
	job.ShardKey = shardKey
	if ttlSeconds > 0 {
		job.ExpiresAt = time.Now().UTC().Add(time.Duration(ttlSeconds) * time.Second)
	}

	if backoffAlgorithm != "" {
		job.BackoffAlgorithm = jobs.BackoffAlgorithm(backoffAlgorithm)
	}
	if backoffJitter != "" {
		job.BackoffJitter = jobs.BackoffJitter(backoffJitter)
	}
	if cronExpr != "" {
		job.CronExpr = cronExpr
		job.Status = jobs.StatusRecurring

		// Parse the cron expression to set the initial next run time (RunAt)
		parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
		if sched, err := parser.Parse(cronExpr); err == nil {
			job.RunAt = sched.Next(time.Now().UTC())
		}
	}

	outbox, err := s.deliveryOutbox()
	if err != nil {
		return nil, apperr.NewInternal("failed to persist job", err)
	}
	deliver := job.Status != jobs.StatusRecurring && allMet
	if err := outbox.SaveWithDelivery(ctx, job, deliver); err != nil {
		s.logger.Error("failed to persist job", "job_id", job.ID, "error", err)
		if strings.Contains(err.Error(), "idx_jobs_dedup_key_unique") || strings.Contains(err.Error(), "duplicate key") {
			return s.duplicateSubmission(ctx, dedupKey, tenantID, mode)
		}
		return nil, apperr.NewInternal("failed to persist job", err)
	}

	// Only enqueue to Redis if it's an actual active job (not a recurring template)
	if deliver {
		if err := s.queue.Enqueue(ctx, job); err != nil {
			s.logger.Error("failed to enqueue job", "job_id", job.ID, "error", err)
			return job, apperr.NewInternal("failed to enqueue job", err)
		}
		if err := outbox.MarkDeliveryConfirmed(ctx, job.ID); err != nil {
			s.logger.Error("failed to confirm queue delivery", "job_id", job.ID, "error", err)
			return job, apperr.NewInternal("failed to confirm queue delivery", err)
		}
	}

	s.publishWebhookEvent(ctx, job, "created", map[string]interface{}{
		"type": job.Type,
	})
	s.publishSSE(job.ID, "created", job.Type, job.TenantID)

	return job, nil
}

// ─── Queue Proxies ───────────────────────────────────────────────────────────

// Dequeue retrieves a job from the queue, verifying DAG dependencies are satisfied.
func (s *JobService) Dequeue(ctx context.Context) (*jobs.Job, error) {
	job, err := s.queue.Dequeue(ctx)
	if err != nil || job == nil {
		return job, err
	}

	// ── DAG Dependency Check ───────────────────────────────────────────────
	// If any dependency isn't completed, release the job back to pending.
	if len(job.Dependencies) > 0 {
		deps, err := s.store.GetByIDs(ctx, job.Dependencies)
		if err != nil {
			s.logger.Warn("dependency check failed, allowing job anyway", "job_id", job.ID, "error", err)
			return job, nil
		}
		for _, dep := range deps {
			if dep.Status != jobs.StatusCompleted {
				s.logger.Info("dependency not satisfied, requeueing job",
					"job_id", job.ID, "dep_id", dep.ID, "dep_status", dep.Status)
				_ = s.store.UpdateStatus(ctx, job.ID, jobs.StatusPending, "")
				_ = s.queue.Ack(ctx, job.ID)
				return nil, nil
			}
		}
	}

	return job, nil
}

// Enqueue proxies the enqueue request to the underlying queue.
func (s *JobService) Enqueue(ctx context.Context, job *jobs.Job) error {
	return s.queue.Enqueue(ctx, job)
}

func (s *JobService) dependenciesComplete(ctx context.Context, ids []string) (bool, error) {
	deps, err := s.store.GetByIDs(ctx, ids)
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

// ReconcilePendingDeliveries drains durable delivery intents after a failed or
// ambiguous enqueue. Each successful batch is removed, so later ticks progress
// beyond the per-tick work budget instead of repeatedly scanning the same jobs.
func (s *JobService) ReconcilePendingDeliveries(ctx context.Context) (int, error) {
	const pageSize = 100
	const maxBatches = 10
	cutoff := time.Now().UTC()
	outbox, err := s.deliveryOutbox()
	if err != nil {
		return 0, err
	}
	if backfiller, ok := s.store.(interface{ BackfillLegacyDeliveries(context.Context) error }); ok {
		if err := backfiller.BackfillLegacyDeliveries(ctx); err != nil {
			return 0, fmt.Errorf("backfill legacy delivery intents: %w", err)
		}
	}
	defer func() {
		if pending, err := outbox.CountPendingDeliveries(ctx); err == nil {
			metrics.DeliveryOutboxPending.Set(float64(pending))
		}
	}()
	var recovered int
	for batch := 0; batch < maxBatches; batch++ {
		ids, err := outbox.ListPendingDeliveries(ctx, cutoff, pageSize)
		if err != nil {
			return recovered, err
		}
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			if err := ctx.Err(); err != nil {
				return recovered, err
			}
			j, err := s.store.GetByID(ctx, id)
			if errors.Is(err, models.ErrJobNotFound) {
				if err := outbox.MarkDeliveryConfirmed(ctx, id); err != nil {
					return recovered, err
				}
				continue
			}
			if err != nil {
				return recovered, err
			}
			if j.Status != jobs.StatusPending {
				if err := outbox.MarkDeliveryConfirmed(ctx, id); err != nil {
					return recovered, err
				}
				continue
			}
			if err := s.queue.Enqueue(ctx, j); err != nil {
				return recovered, fmt.Errorf("reconcile job %s: %w", j.ID, err)
			}
			if err := outbox.MarkDeliveryConfirmed(ctx, id); err != nil {
				return recovered, fmt.Errorf("confirm delivery for job %s: %w", id, err)
			}
			recovered++
			metrics.DeliveryRecoveredTotal.Inc()
		}
		if len(ids) < pageSize {
			break
		}
	}
	return recovered, nil
}

// Ack proxies the acknowledgement to the underlying queue.
func (s *JobService) Ack(ctx context.Context, jobID string) error {
	return s.queue.Ack(ctx, jobID)
}

// Fail proxies the failure report to the underlying queue.
func (s *JobService) Fail(ctx context.Context, jobID string, err error) error {
	// Move to DLQ in Postgres
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	if moveErr := s.store.MoveToDLQ(ctx, jobID, reason); moveErr != nil {
		s.logger.Error("failed to move job to dlq", "job_id", jobID, "error", moveErr)
	}
	return s.queue.Fail(ctx, jobID, err)
}

// ─── GetJobStatus ───────────────────────────────────────────
func (s *JobService) GetJobStatus(ctx context.Context, jobID string) (*jobs.Job, error) {
	j, err := s.store.GetByID(ctx, jobID)
	if err != nil {
		if errors.Is(err, models.ErrJobNotFound) {
			if dlqJob, dlqErr := s.store.GetFromDLQ(ctx, jobID); dlqErr == nil && dlqJob != nil {
				return dlqJob, nil
			}
			return nil, apperr.NewNotFound("job", jobID)
		}
		return nil, apperr.NewInternal("database query failed", err)
	}
	return j, nil
}

// PauseJob sets the paused flag on a job (prevents recurring cron instances).
func (s *JobService) PauseJob(ctx context.Context, jobID string) error {
	job, err := s.store.GetByID(ctx, jobID)
	if err != nil {
		return err
	}
	job.Paused = true
	job.UpdatedAt = time.Now().UTC()
	return s.store.Save(ctx, job)
}

// ResumeJob clears the paused flag on a job.
func (s *JobService) ResumeJob(ctx context.Context, jobID string) error {
	job, err := s.store.GetByID(ctx, jobID)
	if err != nil {
		return err
	}
	job.Paused = false
	job.UpdatedAt = time.Now().UTC()
	return s.store.Save(ctx, job)
}

// UpdateRecurringSchedule changes a recurring template's cron expression and
// computes its next run from the update time.
func (s *JobService) UpdateRecurringSchedule(ctx context.Context, jobID, cronExpr string) (*jobs.Job, error) {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	schedule, err := parser.Parse(cronExpr)
	if cronExpr == "" || err != nil {
		return nil, apperr.NewInvalidArgument("invalid cron_expr")
	}
	job, err := s.store.GetByID(ctx, jobID)
	if err != nil {
		return nil, err
	}
	if job.Status != jobs.StatusRecurring {
		return nil, apperr.NewInvalidArgument("job is not a recurring template")
	}
	now := time.Now().UTC()
	job.CronExpr = cronExpr
	job.RunAt = schedule.Next(now)
	job.UpdatedAt = now
	if err := s.store.Save(ctx, job); err != nil {
		return nil, apperr.NewInternal("failed to update recurring schedule", err)
	}
	return job, nil
}

// CancelJob marks a job as cancelled and removes it from the processing queue.
func (s *JobService) CancelJob(ctx context.Context, jobID string) error {
	if err := s.store.UpdateStatus(ctx, jobID, jobs.StatusCancelled, ""); err != nil {
		return err
	}
	_ = s.queue.Ack(ctx, jobID)
	// Broadcast cancellation to all workers so active executions are killed
	_ = s.queue.PublishCancellation(ctx, jobID)

	s.logger.Info("job cancelled", "job_id", jobID)
	s.publishSSE(jobID, string(jobs.StatusCancelled), "", "")
	return nil
}

// UpdateJobProgress sets the progress percentage (0.0 – 100.0) for an in-flight job.
func (s *JobService) UpdateJobProgress(ctx context.Context, jobID string, progress float64) error {
	if progress < 0 || progress > 100 {
		return fmt.Errorf("progress must be between 0 and 100")
	}
	return s.store.UpdateProgress(ctx, jobID, progress)
}

// UpdateJobStatus updates the job state in the persistent store.
func (s *JobService) UpdateJobStatus(ctx context.Context, jobID string, status jobs.JobStatus, workerID string) error {
	if err := s.store.UpdateStatus(ctx, jobID, status, workerID); err != nil {
		s.logger.Error("failed to update job status", "job_id", jobID, "status", status, "worker", workerID, "error", err)
		return err
	}
	s.logger.Info("job status updated", "job_id", jobID, "status", status, "worker", workerID)
	return nil
}

// UpdateJobResult propagates execution outcomes (success values or error strings) to the store.
func (s *JobService) UpdateJobResult(ctx context.Context, jobID string, status jobs.JobStatus, workerID string, result interface{}) error {
	if err := s.store.UpdateResult(ctx, jobID, status, workerID, result); err != nil {
		return fmt.Errorf("service: failed to update job result: %w", err)
	}

	s.logger.Info("job result updated", "job_id", jobID, "status", status, "worker", workerID)

	job, err := s.store.GetByID(ctx, jobID)
	if err != nil || job == nil {
		return nil
	}

	// Publish SSE event.
	s.publishSSE(jobID, string(status), job.Type, job.TenantID)

	// Publish webhook events: from per-job webhook config AND from persistent tenant webhooks.
	s.publishWebhookEvents(ctx, job, status, result)
	// ── DAG Promotion ─────────────────────────────────────────────────────────
	if status == jobs.StatusCompleted {
		dependentJobs, err := s.store.GetDependentJobs(ctx, jobID)
		if err != nil {
			s.logger.Error("failed to find dependent jobs", "job_id", jobID, "error", err)
		} else if len(dependentJobs) > 0 {
			for _, dJob := range dependentJobs {
				ready, err := s.dependenciesComplete(ctx, dJob.Dependencies)
				if err != nil || !ready || dJob.Paused || dJob.RunAt.After(time.Now()) {
					continue
				}
				if err := s.queue.Enqueue(ctx, dJob); err != nil {
					s.logger.Error("failed to enqueue dependent job", "job_id", dJob.ID, "error", err)
				} else {
					s.logger.Info("dependent job promoted to queue", "parent_id", jobID, "dependent_id", dJob.ID)
				}
			}
		}
	}

	return nil
}

func (s *JobService) publishSSE(jobID, status, jobType, tenantID string) {
	if s.sseBroker == nil {
		return
	}
	s.sseBroker.Publish(sse.Event{
		Kind:   "job",
		JobID:  jobID,
		Status: status,
		Type:   jobType,
		Tenant: tenantID,
	})
}

// publishRateLimitSSE broadcasts a tenant rate-limit rejection to connected
// operators so they can watch limits being hit live.
func (s *JobService) publishRateLimitSSE(tenantID string) {
	if s.sseBroker == nil {
		return
	}
	s.sseBroker.Publish(sse.Event{
		Kind:   "rate_limit",
		Type:   "rate_limit",
		Status: "rejected",
		Tenant: tenantID,
	})
}

func (s *JobService) publishWebhookEvents(ctx context.Context, job *jobs.Job, status jobs.JobStatus, result interface{}) {
	s.publishWebhookEvent(ctx, job, string(status), result)
}

func (s *JobService) publishWebhookEvent(ctx context.Context, job *jobs.Job, event string, result interface{}) {
	webhooksToSend := s.collectWebhookTargetsForEvent(ctx, job, event)

	for _, target := range webhooksToSend {
		errStr := ""
		if event == string(jobs.StatusFailed) {
			if s, ok := result.(string); ok {
				errStr = s
			} else if result != nil {
				errStr = fmt.Sprintf("%v", result)
			}
		}

		eventPayload := map[string]interface{}{
			"job_id":    job.ID,
			"tenant_id": job.TenantID,
			"status":    event,
			"result":    result,
			"error":     errStr,
			"timestamp": time.Now().UTC(),
			"url":       target.URL,
			"secret":    target.Secret,
		}
		if err := s.queue.PublishWebhookEvent(ctx, eventPayload); err != nil {
			s.logger.Error("failed to publish webhook event", "job_id", job.ID, "url", target.URL, "error", err)
		}
	}
}

type webhookTarget struct {
	URL    string
	Secret string
}

func (s *JobService) collectWebhookTargets(ctx context.Context, job *jobs.Job, status jobs.JobStatus) []webhookTarget {
	return s.collectWebhookTargetsForEvent(ctx, job, string(status))
}

func (s *JobService) collectWebhookTargetsForEvent(ctx context.Context, job *jobs.Job, event string) []webhookTarget {
	var targets []webhookTarget

	// 1. Per-job webhook
	if job.Webhook != nil && job.Webhook.URL != "" {
		for _, e := range job.Webhook.Events {
			if webhooks.NormalizeEvent(e) == webhooks.NormalizeEvent(event) {
				targets = append(targets, webhookTarget{URL: job.Webhook.URL, Secret: job.Webhook.Secret})
				break
			}
		}
	}

	// 2. Persistent tenant webhooks
	if s.webhookStore != nil {
		matched, err := s.webhookStore.Match(ctx, job.TenantID, event)
		if err != nil {
			s.logger.Error("failed to match persistent webhooks", "tenant_id", job.TenantID, "error", err)
		} else {
			for _, w := range matched {
				targets = append(targets, webhookTarget{URL: w.URL, Secret: w.Secret})
			}
		}
	}

	return targets
}

// RegisterHeartbeat logs the worker's presence in the queue system.
func (s *JobService) RegisterHeartbeat(ctx context.Context, workerID string) error {
	return s.queue.RegisterHeartbeat(ctx, workerID)
}

// GetActiveWorkers returns information about all connected worker instances.
func (s *JobService) GetActiveWorkers(ctx context.Context) ([]queue.WorkerInfo, error) {
	return s.queue.GetActiveWorkers(ctx)
}

// GetMetrics returns system execution metrics.
func (s *JobService) GetMetrics(ctx context.Context) (queue.QueueMetrics, error) {
	return s.queue.GetMetrics(ctx)
}

// IsProcessed checks if the job already succeeded (idempotency guard).
func (s *JobService) IsProcessed(ctx context.Context, jobID string) (bool, error) {
	return s.queue.IsProcessed(ctx, jobID)
}

// MarkProcessed flags the job as having successfully completed.
func (s *JobService) MarkProcessed(ctx context.Context, jobID string) error {
	return s.queue.MarkProcessed(ctx, jobID)
}

// PromoteScheduledJobs pushes matured delayed tasks to active queues.
func (s *JobService) PromoteScheduledJobs(ctx context.Context) (int, error) {
	return s.queue.PromoteScheduledJobs(ctx)
}

// ReclaimTimedOutJobs finds and re-queues jobs from crashed workers.
func (s *JobService) ReclaimTimedOutJobs(ctx context.Context) (int, error) {
	return s.queue.ReclaimTimedOutJobs(ctx)
}

// ReconcileOrphanedJobs finds jobs stuck in "processing" for this worker
// and moves them back to the queue. Called on worker startup.
func (s *JobService) ReconcileOrphanedJobs(ctx context.Context, workerID string) (int, error) {
	stuckJobs, err := s.store.GetByWorkerAndStatus(ctx, workerID, jobs.StatusProcessing)
	if err != nil {
		return 0, err
	}

	for _, j := range stuckJobs {
		s.logger.Info("reconciling orphaned job", "job_id", j.ID, "worker_id", workerID)
		// Reset status to pending so it can be picked up again
		_ = s.UpdateJobStatus(ctx, j.ID, jobs.StatusPending, "")

		// Re-enqueue the job and CLEAR the old in-flight entry in one sequence.
		if err := s.queue.Enqueue(ctx, j); err == nil {
			_ = s.queue.Ack(ctx, j.ID)
		}
	}

	return len(stuckJobs), nil
}

// GetJobByIDs returns multiple jobs by their IDs.
func (s *JobService) GetJobByIDs(ctx context.Context, ids []string) ([]*jobs.Job, error) {
	return s.store.GetByIDs(ctx, ids)
}

// QueueLengths returns pending job counts segmented by queue type and tenant.
func (s *JobService) QueueLengths(ctx context.Context) (map[string]map[string]int64, error) {
	return s.store.GetQueueLengths(ctx)
}

// RateLimitStatus returns the current per-tenant rate-limit usage.
func (s *JobService) RateLimitStatus(ctx context.Context) ([]queue.TenantRateStatus, error) {
	return s.queue.RateLimitStatus(ctx)
}

// PriorityPartitionDepths returns queue depths by priority tier and partition.
func (s *JobService) PriorityPartitionDepths(ctx context.Context) (queue.PriorityDepthReport, error) {
	return s.queue.PriorityPartitionDepths(ctx)
}

// SearchJobs returns jobs matching the given filter.
func (s *JobService) SearchJobs(ctx context.Context, filter models.JobFilter) ([]*jobs.Job, error) {
	return s.store.SearchJobs(ctx, filter)
}

// RecurringJobsDue scans for recurring job templates that are due,
// spawns a single active instance, and updates the template's next RunAt time.
func (s *JobService) RecurringJobsDue(ctx context.Context) (int, error) {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

	// Fetch ALL recurring job templates. Since there shouldn't be millions of templates, Limit: 10000 is safer.
	templates, err := s.store.SearchJobs(ctx, models.JobFilter{
		Status: string(jobs.StatusRecurring),
		Limit:  10000,
	})
	if err != nil {
		return 0, err
	}

	now := time.Now().UTC()
	var count int

	for _, t := range templates {
		if t.Paused || t.CronExpr == "" {
			continue
		}

		// If RunAt is in the future, it's not due yet.
		if t.RunAt.After(now) {
			continue
		}

		sched, err := parser.Parse(t.CronExpr)
		if err != nil {
			s.logger.Warn("invalid cron expr on job template", "job_id", t.ID, "cron", t.CronExpr, "error", err)
			continue
		}

		// 1. Spawn a single active instance for this tick
		instance := *t   // shallow copy
		instance.ID = "" // let store/queue generate a new ID, but wait, jobs.NewJob logic does this.
		instance.ID = jobs.NewJob(t.Type, t.Payload, t.Labels, t.Priority, t.MaxRetries, time.Time{}, t.CorrelationID, t.Timeout, t.Version, t.TenantID).ID
		instance.Status = jobs.StatusPending
		instance.CronExpr = "" // The instance is not a recurring job itself
		instance.CreatedAt = now
		instance.UpdatedAt = now
		instance.RunAt = now
		instance.Retries = 0

		if err := s.store.Save(ctx, &instance); err != nil {
			s.logger.Error("failed to save recurring job instance", "error", err)
			continue
		}
		if err := s.queue.Enqueue(ctx, &instance); err != nil {
			s.logger.Error("failed to enqueue recurring job instance", "error", err)
			continue
		}
		count++

		// 2. Update the template's next RunAt
		t.RunAt = sched.Next(now)
		t.UpdatedAt = now
		if err := s.store.Save(ctx, t); err != nil {
			s.logger.Error("failed to update recurring job template run_at", "error", err)
		}
	}

	return count, nil
}

// ListQueueLengths returns pending job counts segmented by queue and tenant.
func (s *JobService) ListQueueLengths(ctx context.Context) (map[string]map[string]int64, error) {
	return s.store.GetQueueLengths(ctx)
}

// ─── DLQ Methods ──────────────────────────────────────────────────────────────

func (s *JobService) ListFailedJobs(ctx context.Context, tenantID, jobType string, limit, offset int) ([]*jobs.Job, error) {
	return s.store.ListDLQ(ctx, tenantID, jobType, limit, offset)
}

// CountFailedJobs returns the total number of permanently failed jobs matching filters.
func (s *JobService) CountFailedJobs(ctx context.Context, tenantID, jobType string) (int64, error) {
	return s.store.CountDLQ(ctx, tenantID, jobType)
}

// JobStatusCounts returns job counts grouped by status, optionally scoped to a tenant.
func (s *JobService) JobStatusCounts(ctx context.Context, tenantID string) (map[string]int64, error) {
	statuses := []jobs.JobStatus{
		jobs.StatusPending,
		jobs.StatusProcessing,
		jobs.StatusCompleted,
		jobs.StatusFailed,
		jobs.StatusCancelled,
	}
	counts := make(map[string]int64, len(statuses))
	for _, st := range statuses {
		n, err := s.store.CountJobs(ctx, models.JobFilter{
			TenantID: tenantID,
			Status:   string(st),
		})
		if err != nil {
			return nil, err
		}
		counts[string(st)] = n
	}
	return counts, nil
}

// CountJobs returns the number of jobs matching a filter.
func (s *JobService) CountJobs(ctx context.Context, filter models.JobFilter) (int64, error) {
	return s.store.CountJobs(ctx, filter)
}

// RevokeClient removes all API keys for a tenant.
func (s *JobService) RevokeClient(ctx context.Context, tenantID string) error {
	return s.store.RevokeClient(ctx, tenantID)
}

// RotateClientKey revokes existing keys and registers a new one.
func (s *JobService) RotateClientKey(ctx context.Context, tenantID string) (string, error) {
	if err := s.store.RevokeClient(ctx, tenantID); err != nil {
		return "", err
	}
	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		return "", err
	}
	rawKey := "tq_live_" + hex.EncodeToString(keyBytes)
	hash := sha256.Sum256([]byte(rawKey))
	if err := s.store.RegisterClient(ctx, tenantID, hex.EncodeToString(hash[:])); err != nil {
		return "", err
	}
	return rawKey, nil
}

func (s *JobService) UpdateTenantConfig(ctx context.Context, tenantID string, concurrencyLimit int) error {
	return s.queue.UpdateTenantConfig(ctx, tenantID, concurrencyLimit)
}

func (s *JobService) ReplayJob(ctx context.Context, jobID, tenantID string) (*jobs.Job, error) {
	job, err := s.store.GetFromDLQ(ctx, jobID)
	if err != nil {
		// Fallback for older failed jobs still in main table
		job, err = s.store.GetByID(ctx, jobID)
		if err != nil {
			return nil, err
		}
	} else {
		// It's in DLQ, let's delete it from there
		s.store.DeleteFromDLQ(ctx, jobID)
	}

	if tenantID != "" && tenantID != "operator" && job.TenantID != tenantID {
		return nil, apperr.NewForbidden("you do not own this job")
	}

	// Reset job state
	job.Status = jobs.StatusPending
	job.Retries = 0
	job.UpdatedAt = time.Now().UTC()
	job.ProcessedBy = ""
	job.Result = nil

	if err := s.store.Save(ctx, job); err != nil {
		return nil, err
	}

	if err := s.queue.Enqueue(ctx, job); err != nil {
		return nil, err
	}

	return job, nil
}

func (s *JobService) DeleteJob(ctx context.Context, jobID, tenantID string) error {
	job, err := s.store.GetByID(ctx, jobID)
	if err != nil {
		return err
	}
	if tenantID != "" && tenantID != "operator" && job.TenantID != tenantID {
		return apperr.NewForbidden("you do not own this job")
	}
	return s.store.DeleteJob(ctx, jobID)
}

// PurgeJobsBefore deletes terminal jobs (completed/failed/cancelled) older than the given timestamp.
// Returns the count of purged jobs. Used for TTL-based auto-cleanup in the scheduler.
func (s *JobService) PurgeJobsBefore(ctx context.Context, olderThan time.Time) (int64, error) {
	var total int64
	for _, status := range []jobs.JobStatus{jobs.StatusCompleted, jobs.StatusFailed, jobs.StatusCancelled} {
		n, err := s.store.DeleteJobsBefore(ctx, "", string(status), "", olderThan)
		if err != nil {
			return total, err
		}
		total += n
	}
	return total, nil
}

func (s *JobService) BulkPurgeDLQ(ctx context.Context, tenantID, jobType string, olderThan time.Time) (int64, error) {
	return s.store.DeleteDLQBefore(ctx, tenantID, jobType, olderThan)
}

// ReconcileDeferredJobs moves deferred jobs back to the main queue if their concurrency limits allow.
func (s *JobService) ReconcileDeferredJobs(ctx context.Context) (int, error) {
	return s.queue.ReconcileDeferredJobs(ctx)
}

// ArchiveOldJobs archives jobs that are completed/failed and older than maxAge.
func (s *JobService) ArchiveOldJobs(ctx context.Context, maxAge time.Duration) (int64, error) {
	if maxAge <= 0 {
		return 0, nil
	}
	cutoff := time.Now().UTC().Add(-maxAge)
	return s.store.ArchiveOldJobs(ctx, cutoff)
}

// PurgeRetainedData removes a bounded batch of expired PostgreSQL archive and
// dead-letter records. Production uses PostgreSQL as the authoritative store.
func (s *JobService) PurgeRetainedData(ctx context.Context, age time.Duration) (int64, int64, error) {
	if age <= 0 {
		return 0, 0, nil
	}
	purger, ok := s.store.(interface {
		PurgeRetainedData(context.Context, time.Time, int) (int64, int64, error)
	})
	if !ok {
		return 0, 0, nil
	}
	return purger.PurgeRetainedData(ctx, time.Now().UTC().Add(-age), 10000)
}

func (s *JobService) SubscribeCancellations(ctx context.Context) (<-chan string, error) {
	return s.queue.SubscribeCancellations(ctx)
}

// PromoteReadyDAGJobs finds pending jobs with met dependencies and enqueues them.
func (s *JobService) PromoteReadyDAGJobs(ctx context.Context) (int64, error) {
	jobs, err := s.store.GetReadyDAGJobs(ctx, 100)
	if err != nil {
		return 0, err
	}
	var count int64
	for _, j := range jobs {
		if j.Paused || j.RunAt.After(time.Now()) {
			continue
		}
		if err := s.queue.Enqueue(ctx, j); err != nil {
			return count, fmt.Errorf("promote dependent job %s: %w", j.ID, err)
		}
		count++
	}
	return count, nil
}

// PauseJobType pauses execution for a specific job type.
func (s *JobService) PauseJobType(ctx context.Context, jobType string) error {
	return s.queue.PauseJobType(ctx, jobType)
}

// ResumeJobType resumes execution for a specific job type.
func (s *JobService) ResumeJobType(ctx context.Context, jobType string) error {
	return s.queue.ResumeJobType(ctx, jobType)
}

// IsJobTypePaused checks if a specific job type is currently paused.
func (s *JobService) IsJobTypePaused(ctx context.Context, jobType string) (bool, error) {
	return s.queue.IsJobTypePaused(ctx, jobType)
}

// GetPausedJobTypes returns a list of all currently paused job types.
func (s *JobService) GetPausedJobTypes(ctx context.Context) ([]string, error) {
	return s.queue.GetPausedJobTypes(ctx)
}

func (s *JobService) DeleteDLQJob(ctx context.Context, jobID, tenantID string) error {
	job, err := s.store.GetFromDLQ(ctx, jobID)
	if err != nil {
		// Fallback
		return s.DeleteJob(ctx, jobID, tenantID)
	}
	if tenantID != "" && tenantID != "operator" && job.TenantID != tenantID {
		return apperr.NewForbidden("you do not own this job")
	}
	return s.store.DeleteFromDLQ(ctx, jobID)
}

// DequeueBatch pops up to 'max' jobs from the queue.
func (s *JobService) DequeueBatch(ctx context.Context, max int) ([]*jobs.Job, error) {
	return s.queue.DequeueBatch(ctx, max)
}
