package executor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"task-queue-system/internal/jobs"
	"task-queue-system/internal/metrics"
	"task-queue-system/internal/service"
	"task-queue-system/internal/tracing"
	"task-queue-system/internal/worker/limiter"
	"task-queue-system/internal/worker/plugin"
)

// defaultSLATarget is the fallback SLA duration when none is configured.
const defaultSLATarget = 5 * time.Second

// WorkerProcessor orchestrates the full job lifecycle for a single worker:
//
//  1. Pull a job from the queue (blocking)
//  2. Execute it via JobExecutor
//  3. On success  → Ack  (mark completed)
//  4. On failure  → retry if retries < maxRetries, otherwise Fail permanently
//
// It is meant to be embedded inside a goroutine (e.g. pool.Pool) and driven
// by Run, but ProcessOnce can be called directly in tests or one-shot scripts.
type WorkerProcessor struct {
	batchSize int
	name      string
	service   *service.JobService
	exec      *JobExecutor
	limiter   limiter.RateLimiter
	logger    *slog.Logger

	slaTarget time.Duration

	onBusy func()
	onIdle func()

	onRegister   func(string, context.CancelFunc)
	onUnregister func(string)
}

// NewWorkerProcessor creates a WorkerProcessor.
// name is used for log attribution and job metadata. limiter can be nil if no rate limiting applies.
// slaTarget of 0 means use the default (5s).
func NewWorkerProcessor(name string, svc *service.JobService, je *JobExecutor, l limiter.RateLimiter, logger *slog.Logger, slaTarget time.Duration, batchSize int) *WorkerProcessor {
	if slaTarget <= 0 {
		slaTarget = defaultSLATarget
	}
	return &WorkerProcessor{
		name:      name,
		service:   svc,
		exec:      je,
		limiter:   l,
		logger:    logger.With("worker_id", name),
		slaTarget: slaTarget,
		batchSize: batchSize,
	}
}

func (wp *WorkerProcessor) SetHooks(onBusy, onIdle func()) {
	wp.onBusy = onBusy
	wp.onIdle = onIdle
}

// Run loops continuously, processing one job per iteration.
// It exits cleanly when ctx is cancelled (graceful shutdown).
// Transient dequeue errors are logged and briefly backed off before retrying.
func (wp *WorkerProcessor) Run(ctx context.Context) {
	wp.logger.Info("worker processor started")
	defer wp.logger.Info("worker processor stopped")

	for {
		// Honour shutdown before blocking on Dequeue.
		select {
		case <-ctx.Done():
			return
		default:
		}

		if err := wp.ProcessBatch(ctx, wp.batchSize); err != nil {
			if ctx.Err() != nil {
				return // clean shutdown, not a real error
			}
			if errors.Is(err, context.DeadlineExceeded) || isEmptyQueueErr(err) {
				continue
			}
			wp.logger.Warn("transient error, backing off", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
		}
	}
}

func isEmptyQueueErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return msg == "queue: dequeue timed out, no jobs available" ||
		msg == "redis: nil" ||
		msg == "queue: BRPOP failed: redis: connection pool timeout"
}

// ProcessOnce pulls exactly one job from the queue and runs it through the
// full success / retry / fail lifecycle. Returns an error only for transient
// infrastructure failures (e.g. queue unavailable) — job-level failures are
// handled internally and do NOT bubble up as errors here.
func (wp *WorkerProcessor) executeSingle(ctx context.Context, p plugin.JobPlugin, job *jobs.Job) {

	// Identify this worker on the job object.
	job.ProcessedBy = wp.name

	// Propagate trace context from the job for continued distributed tracing.
	if job.TraceID != "" {
		ctx = tracing.WithTraceID(ctx, job.TraceID)
	}

	log := wp.logger.With(
		"job_id", job.ID,
		"job_type", job.Type,
		"correlation_id", job.CorrelationID,
		"worker_id", wp.name,
	)
	log.Info("processing job dequeued", "status", jobs.StatusProcessing)

	// Inject the JobService as a Submitter for plugins that need to spawn sub-jobs
	ctx = plugin.WithSubmitter(ctx, wp.service)

	// 1. Fast Redis Check
	isDone, _ := wp.service.IsProcessed(ctx, job.ID)
	if isDone {
		stored, err := wp.service.GetJobStatus(ctx, job.ID)
		if err == nil && stored != nil && (stored.Status == jobs.StatusCompleted || stored.Status == jobs.StatusFailed || stored.Status == jobs.StatusCancelled) {
			log.Info("skipping duplicate execution; processed marker and terminal store state agree")
			_ = wp.service.Ack(ctx, job.ID)
			return
		}
		log.Warn("processed marker has no terminal store state; retrying job", "store_error", err)
	}

	// 2. Operator Panic Button Check (Queue Paused)
	isPaused, err := wp.service.IsJobTypePaused(ctx, job.Type)
	if err == nil && isPaused {
		log.Warn("job type is paused by operator (panic button), deferring job", "delay", "10s")
		wp.deferJob(ctx, context.Background(), job, log)
		return
	}

	// 2.5 Job Expiration / TTL Check
	if !job.ExpiresAt.IsZero() && time.Now().UTC().After(job.ExpiresAt) {
		log.Error("job has expired (TTL exceeded), permanently failing")
		_ = wp.service.Fail(ctx, job.ID, errors.New("job expired (TTL exceeded)"))
		_ = wp.service.Ack(ctx, job.ID)
		return
	}

	// 3. Persistent Store Check (Fallback)
	storedJob, err := wp.service.GetJobStatus(ctx, job.ID)
	if err == nil && storedJob != nil {
		if storedJob.Status == jobs.StatusCompleted || storedJob.Status == jobs.StatusFailed || storedJob.Status == jobs.StatusCancelled {
			log.Info("skipping duplicate execution; job already finished in database", "final_status", storedJob.Status)
			_ = wp.service.Ack(ctx, job.ID) // clear from broker
			return
		}
	}

	// Transition DB state to Processing immediately and attach worker ID.
	_ = wp.service.UpdateJobStatus(ctx, job.ID, jobs.StatusProcessing, wp.name)

	// ── Metrics: Busy ────────────────────────────────────────────────────────
	metrics.WorkerUtilization.Inc()
	if wp.onBusy != nil {
		wp.onBusy()
	}
	defer func() {
		metrics.WorkerUtilization.Dec()
		if wp.onIdle != nil {
			wp.onIdle()
		}
	}()

	// Detach context cancellation for the rest of the job lifecycle.
	// This guarantees that if a SIGINT/SIGTERM arrives while a job is running,
	// the worker will FINISH the job before exiting, rather than aborting
	// the active task mid-flight.
	execCtx := context.WithoutCancel(ctx)
	if job.TraceID != "" {
		execCtx = tracing.WithTraceID(execCtx, job.TraceID)
	}

	// ── Rate Limit Check ──────────────────────────────────────────────────────
	// Wait logic consumes a token globally. We use the original 'ctx' here so
	// that a shutdown signal can immediately interrupt the wait.
	if wp.limiter != nil {
		if err := wp.limiter.Wait(ctx); err != nil {
			// If context cancels while waiting for a token, we safely abandon.
			// The in-flight job will be rescued by the reaper/DLQ reconciler natively.
			return // We just abandon
		}
	}

	// ── Step 2: Execute ───────────────────────────────────────────────────────
	// We wrap the execution in a timeout to ensure a single hanging task
	// does not block this worker thread indefinitely.
	timeout := 60 * time.Second
	if job.Timeout > 0 {
		timeout = time.Duration(job.Timeout) * time.Second
	}
	jobCtx, cancel := context.WithTimeout(execCtx, timeout)
	defer cancel()
	execCtx, cancelFunc := context.WithCancel(execCtx)
	if wp.onRegister != nil {
		wp.onRegister(job.ID, cancelFunc)
	}
	defer func() {
		cancelFunc()
		if wp.onUnregister != nil {
			wp.onUnregister(job.ID)
		}
	}()

	ctx, span := tracing.Start(ctx, "job.execute")
	defer span.End()
	span.SetAttributes(
		attribute.String("job.id", job.ID),
		attribute.String("job.type", job.Type),
		attribute.String("job.tenant_id", job.TenantID),
		attribute.String("job.correlation_id", job.CorrelationID),
		attribute.String("job.priority", string(job.Priority)),
		attribute.String("worker.name", wp.name),
	)

	start := time.Now()
	progressCtx := plugin.WithProgressCallback(jobCtx, func(pct float64) {
		_ = wp.service.UpdateJobProgress(execCtx, job.ID, pct)
	})
	result, execErr := wp.exec.Execute(progressCtx, job)
	elapsed := time.Since(start)

	if execErr == nil {
		span.SetStatus(codes.Ok, "completed")
		// ── Handle Success ────────────────────────────────────────────────────────
		log.Info("job succeeded", "status", jobs.StatusCompleted, "execution_time_ms", time.Since(start).Milliseconds())

		// Persist the terminal state before setting the Redis processed marker.
		// A hard crash between these operations must leave the job eligible for
		// re-execution, rather than silently acknowledging unfinished work.
		_ = wp.service.UpdateJobProgress(execCtx, job.ID, 100)
		if err := wp.service.UpdateJobResult(execCtx, job.ID, jobs.StatusCompleted, wp.name, result); err != nil {
			log.Error("failed to persist completed job; leaving it in flight for recovery", "error", err)
			return
		}
		if err := wp.service.MarkProcessed(execCtx, job.ID); err != nil {
			log.Warn("failed to set processed marker; terminal store state remains authoritative", "error", err)
		}
		if err := wp.service.Ack(execCtx, job.ID); err != nil {
			log.Error("failed to ack completed job; terminal store state will suppress replay", "error", err)
		}

		// ── Metrics: Success ─────────────────────────────────────────────────────
		metrics.JobTotal.WithLabelValues(job.Type, job.TenantID, "completed").Inc()
		metrics.JobLatency.WithLabelValues(job.Type, job.TenantID).Observe(elapsed.Seconds())

		// SLA Tracking
		compliant := "false"
		if elapsed < wp.slaTarget {
			compliant = "true"
		}
		metrics.JobSLACompliance.WithLabelValues(job.Type, job.TenantID, compliant).Inc()

		return
	}

	// ── Step 3b: Failure → decide retry or permanent fail ────────────────────
	span.RecordError(execErr)
	span.SetStatus(codes.Error, execErr.Error())
	log.Error("job execution failed",
		"status", "error",
		"error", execErr,
		"execution_time_ms", elapsed.Milliseconds(),
		"retries_used", job.Retries,
		"max_retries", job.MaxRetries,
	)

	if errors.Is(execErr, ErrCircuitOpen) {
		log.Warn("circuit breaker open, requeuing job without consuming retry")
		_ = wp.service.UpdateJobStatus(execCtx, job.ID, jobs.StatusPending, wp.name)
		// Requeue with backoff but do not increment job.Retries
		wp.deferJob(ctx, execCtx, job, log)
		metrics.JobTotal.WithLabelValues(job.Type, job.TenantID, "retry").Inc()
	} else if job.Retries < job.MaxRetries {
		_ = wp.service.UpdateJobStatus(execCtx, job.ID, jobs.StatusPending, wp.name)
		wp.retry(ctx, execCtx, job, log)
		// Metrics: Retry counts as a partial failure but not a terminal one for this metric
		metrics.JobTotal.WithLabelValues(job.Type, job.TenantID, "retry").Inc()
	} else {
		_ = wp.service.UpdateJobResult(execCtx, job.ID, jobs.StatusFailed, wp.name, execErr.Error())
		wp.permanentlyFail(execCtx, job, execErr, log)
		metrics.JobTotal.WithLabelValues(job.Type, job.TenantID, "failed").Inc()
	}

	metrics.JobLatency.WithLabelValues(job.Type, job.TenantID).Observe(elapsed.Seconds())

	// SLA Tracking: Even failed jobs contribute to SLA statistics
	compliant := "false"
	if elapsed < wp.slaTarget {
		compliant = "true"
	}
	metrics.JobSLACompliance.WithLabelValues(job.Type, job.TenantID, compliant).Inc()

	return
}

// ── private helpers ───────────────────────────────────────────────────────────

// retry increments the retry counter, calculates the exponential backoff delay,
// updates the job RunAt time, saves the state, re-enqueues the job as a scheduled
// delayed job in Redis, and acks the current in-flight record.
// This is entirely non-blocking: the worker thread does NOT sleep and is freed immediately.
func (wp *WorkerProcessor) retry(shutdownCtx, execCtx context.Context, job *jobs.Job, log *slog.Logger) {
	job.Retries++
	job.Status = jobs.StatusPending
	job.ProcessedBy = ""
	now := time.Now().UTC()
	job.UpdatedAt = now

	delay := jobs.BackoffDelay(job)
	job.RunAt = now.Add(delay)

	log.Warn("scheduling job for non-blocking retry with backoff",
		"next_attempt", job.Retries+1,
		"max_retries", job.MaxRetries,
		"delay", delay.String(),
		"run_at", job.RunAt.Format(time.RFC3339),
	)

	// Persist updated retry state in the store
	if wp.service != nil && wp.service.Store() != nil {
		if err := wp.service.Store().Save(execCtx, job); err != nil {
			log.Error("failed to update job retry state in store", "error", err)
		}
	}

	if err := wp.service.Enqueue(execCtx, job); err != nil {
		log.Error("failed to re-enqueue job for retry", "error", err)
		return
	}

	// Ack removes the old in-flight record; the freshly delayed copy will be promoted by scheduler.
	if err := wp.service.Ack(execCtx, job.ID); err != nil {
		log.Error("failed to ack original entry after re-enqueue", "error", err)
	}
}

// deferJob re-enqueues the job without incrementing the retry counter, applying
// a short fixed delay (5s) via delayed scheduling in Redis without blocking the worker.
func (wp *WorkerProcessor) deferJob(shutdownCtx, execCtx context.Context, job *jobs.Job, log *slog.Logger) {
	job.Status = jobs.StatusPending
	job.ProcessedBy = ""
	now := time.Now().UTC()
	job.UpdatedAt = now

	delay := 5 * time.Second
	job.RunAt = now.Add(delay)

	log.Warn("scheduling job for non-blocking deferral",
		"delay", delay.String(),
		"run_at", job.RunAt.Format(time.RFC3339),
	)

	if wp.service != nil && wp.service.Store() != nil {
		if err := wp.service.Store().Save(execCtx, job); err != nil {
			log.Error("failed to update deferred job state in store", "error", err)
		}
	}

	if err := wp.service.Enqueue(execCtx, job); err != nil {
		log.Error("failed to re-enqueue job for deferral", "error", err)
		return
	}

	if err := wp.service.Ack(execCtx, job.ID); err != nil {
		log.Error("failed to ack original entry after re-enqueue", "error", err)
	}
}

// permanentlyFail calls the service to move job to DLQ and cleanup.
func (wp *WorkerProcessor) permanentlyFail(ctx context.Context, job *jobs.Job, reason error, log *slog.Logger) {
	log.Error("job exhausted all retries, marking as failed", "total_attempts", job.Retries+1)

	if err := wp.service.Fail(ctx, job.ID, reason); err != nil {
		log.Error("failed to mark job as permanently failed", "error", err)
	}
}

// SetCancelHooks configures callbacks to register and unregister context cancellations.
func (wp *WorkerProcessor) SetCancelHooks(register func(jobID string, cancel context.CancelFunc), unregister func(jobID string)) {
	wp.onRegister = register
	wp.onUnregister = unregister
}

// ProcessBatch pulls a batch of jobs and processes them grouped by type.
func (wp *WorkerProcessor) ProcessBatch(ctx context.Context, batchSize int) error {
	batchJobs, err := wp.service.DequeueBatch(ctx, batchSize)
	if err != nil {
		return err
	}
	if len(batchJobs) == 0 {
		return nil // nothing to do
	}

	if wp.onBusy != nil {
		wp.onBusy()
		defer wp.onIdle()
	}

	// Group jobs by type
	groups := make(map[string][]*jobs.Job)
	for _, j := range batchJobs {
		groups[j.Type] = append(groups[j.Type], j)
	}

	for jobType, group := range groups {
		p := wp.exec.GetPlugin(jobType)
		if p == nil {
			// Fail all jobs in this group
			for _, j := range group {
				wp.logger.Error("no plugin registered for job type", "job_type", jobType, "job_id", j.ID)
				_ = wp.service.Fail(ctx, j.ID, fmt.Errorf("no plugin registered for job type: %s", jobType))
			}
			continue
		}

		// If it's a BatchJobPlugin, execute them together
		if bp, ok := p.(plugin.BatchJobPlugin); ok {
			wp.executeBatchPlugin(ctx, bp, group)
		} else {
			// Otherwise, execute them sequentially or concurrently
			for _, j := range group {
				wp.executeSingle(ctx, p, j) // We will extract the logic of ProcessOnce into executeSingle
			}
		}
	}
	return nil
}

func (wp *WorkerProcessor) executeBatchPlugin(ctx context.Context, bp plugin.BatchJobPlugin, batch []*jobs.Job) {
	// A simple wrapper to execute a batch using a BatchJobPlugin
	if len(batch) == 0 {
		return
	}

	wp.logger.Info("executing batch", "job_type", batch[0].Type, "size", len(batch))

	execCtx := context.WithoutCancel(ctx)
	timeout := 60 * time.Second
	jobCtx, cancel := context.WithTimeout(execCtx, timeout)
	defer cancel()

	results, errorsList := bp.BatchExecute(jobCtx, batch)

	for i, job := range batch {
		if i < len(errorsList) && errorsList[i] != nil {
			// Fail
			_ = wp.service.UpdateJobResult(execCtx, job.ID, jobs.StatusFailed, wp.name, errorsList[i].Error())
			wp.permanentlyFail(execCtx, job, errorsList[i], wp.logger)
		} else {
			// Success
			_ = wp.service.UpdateJobProgress(execCtx, job.ID, 100)

			var res interface{}
			if i < len(results) {
				res = results[i]
			}
			if err := wp.service.UpdateJobResult(execCtx, job.ID, jobs.StatusCompleted, wp.name, res); err != nil {
				wp.logger.Error("failed to persist completed batch job; leaving it in flight for recovery", "job_id", job.ID, "error", err)
				continue
			}
			if err := wp.service.MarkProcessed(execCtx, job.ID); err != nil {
				wp.logger.Warn("failed to set processed marker for batch job", "job_id", job.ID, "error", err)
			}
			if err := wp.service.Ack(execCtx, job.ID); err != nil {
				wp.logger.Error("failed to ack completed batch job", "job_id", job.ID, "error", err)
			}
		}
	}
}
