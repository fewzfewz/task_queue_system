package service

import (
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"testing"
	"time"

	"log/slog"

	"task-queue-system/internal/api/middleware"
	"task-queue-system/internal/errors"
	"task-queue-system/internal/jobs"
	"task-queue-system/internal/queue"
	"task-queue-system/internal/storage/models"
)

// mockQueue implements queue.Queue for testing.
type mockQueue struct {
	enqueueFunc           func(ctx context.Context, job *jobs.Job) error
	dequeueFunc           func(ctx context.Context) (*jobs.Job, error)
	ackFunc               func(ctx context.Context, jobID string) error
	failFunc              func(ctx context.Context, jobID string, err error) error
	sizeFunc              func(ctx context.Context) (int64, error)
	isAllowedFunc         func(ctx context.Context, tenantID string) (bool, error)
	rateLimitStatusFunc   func(ctx context.Context) ([]queue.TenantRateStatus, error)
	getFailedJobsFunc     func(ctx context.Context) ([]*jobs.Job, error)
	getMetricsFunc        func(ctx context.Context) (queue.QueueMetrics, error)
	registerHeartbeatFunc func(ctx context.Context, workerID string) error
	getActiveWorkersFunc  func(ctx context.Context) ([]queue.WorkerInfo, error)
	isProcessedFunc       func(ctx context.Context, jobID string) (bool, error)
	markProcessedFunc     func(ctx context.Context, jobID string) error
	promoteFunc           func(ctx context.Context) (int, error)
	reclaimFunc           func(ctx context.Context) (int, error)
	publishWebhookFunc    func(ctx context.Context, event interface{}) error
}

func (m *mockQueue) Enqueue(ctx context.Context, job *jobs.Job) error {
	if m.enqueueFunc != nil {
		return m.enqueueFunc(ctx, job)
	}
	return nil
}

func (m *mockQueue) Dequeue(ctx context.Context) (*jobs.Job, error) {
	if m.dequeueFunc != nil {
		return m.dequeueFunc(ctx)
	}
	return nil, nil
}

func (m *mockQueue) Ack(ctx context.Context, jobID string) error {
	if m.ackFunc != nil {
		return m.ackFunc(ctx, jobID)
	}
	return nil
}

func (m *mockQueue) Fail(ctx context.Context, jobID string, err error) error {
	if m.failFunc != nil {
		return m.failFunc(ctx, jobID, err)
	}
	return nil
}

func (m *mockQueue) Size(ctx context.Context) (int64, error) {
	if m.sizeFunc != nil {
		return m.sizeFunc(ctx)
	}
	return 0, nil
}

func (m *mockQueue) IsAllowed(ctx context.Context, tenantID string) (bool, error) {
	if m.isAllowedFunc != nil {
		return m.isAllowedFunc(ctx, tenantID)
	}
	return true, nil
}

func (m *mockQueue) UpdateTenantConfig(ctx context.Context, tenantID string, concurrencyLimit int) error {
	return nil
}
func (m *mockQueue) RateLimitStatus(ctx context.Context) ([]queue.TenantRateStatus, error) {
	if m.rateLimitStatusFunc != nil {
		return m.rateLimitStatusFunc(ctx)
	}
	return []queue.TenantRateStatus{}, nil
}

func (m *mockQueue) PriorityPartitionDepths(_ context.Context) (queue.PriorityDepthReport, error) {
	return queue.PriorityDepthReport{}, nil
}

func (m *mockQueue) GetFailedJobs(ctx context.Context) ([]*jobs.Job, error) {
	if m.getFailedJobsFunc != nil {
		return m.getFailedJobsFunc(ctx)
	}
	return nil, nil
}

func (m *mockQueue) GetMetrics(ctx context.Context) (queue.QueueMetrics, error) {
	if m.getMetricsFunc != nil {
		return m.getMetricsFunc(ctx)
	}
	return queue.QueueMetrics{}, nil
}

func (m *mockQueue) RegisterHeartbeat(ctx context.Context, workerID string) error {
	if m.registerHeartbeatFunc != nil {
		return m.registerHeartbeatFunc(ctx, workerID)
	}
	return nil
}

func (m *mockQueue) GetActiveWorkers(ctx context.Context) ([]queue.WorkerInfo, error) {
	if m.getActiveWorkersFunc != nil {
		return m.getActiveWorkersFunc(ctx)
	}
	return nil, nil
}

func (m *mockQueue) IsProcessed(ctx context.Context, jobID string) (bool, error) {
	if m.isProcessedFunc != nil {
		return m.isProcessedFunc(ctx, jobID)
	}
	return false, nil
}

func (m *mockQueue) MarkProcessed(ctx context.Context, jobID string) error {
	if m.markProcessedFunc != nil {
		return m.markProcessedFunc(ctx, jobID)
	}
	return nil
}

func (m *mockQueue) PromoteScheduledJobs(ctx context.Context) (int, error) {
	if m.promoteFunc != nil {
		return m.promoteFunc(ctx)
	}
	return 0, nil
}

func (m *mockQueue) ReclaimTimedOutJobs(ctx context.Context) (int, error) {

	if m.reclaimFunc != nil {
		return m.reclaimFunc(ctx)
	}
	return 0, nil
}

func (m *mockQueue) PublishWebhookEvent(ctx context.Context, event interface{}) error {
	if m.publishWebhookFunc != nil {
		return m.publishWebhookFunc(ctx, event)
	}
	return nil
}

func newService(q queue.Queue, store models.Store) *JobService {
	return New(q, store, slog.Default(), 0)
}

func TestCreateJob_Valid(t *testing.T) {
	store := models.NewInMemoryStore()
	q := &mockQueue{}
	svc := newService(q, store)

	job, err := svc.CreateJob(context.Background(), "email", map[string]interface{}{"to": "a@b.com"}, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if job.ID == "" {
		t.Fatal("expected non-empty job ID")
	}
	if job.Status != jobs.StatusPending {
		t.Fatalf("expected status pending, got %s", job.Status)
	}
	if job.TenantID != "tenant-a" {
		t.Fatalf("expected tenant-a, got %s", job.TenantID)
	}

	// Verify it was persisted
	stored, err := store.GetByID(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("expected job to be persisted: %v", err)
	}
	if stored.Type != "email" {
		t.Fatalf("expected job type 'email', got '%s'", stored.Type)
	}
}

func TestCreateJob_UnconfirmedDeliveryCanBeReconciled(t *testing.T) {
	store := models.NewInMemoryStore()
	shouldFail := true
	enqueues := 0
	q := &mockQueue{enqueueFunc: func(_ context.Context, _ *jobs.Job) error {
		if shouldFail {
			return fmt.Errorf("redis unavailable")
		}
		enqueues++
		return nil
	}}
	svc := newService(q, store)
	job, err := svc.CreateJob(context.Background(), "email", map[string]interface{}{"to": "a@b.com"}, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	if err == nil || job == nil {
		t.Fatalf("expected saved job and enqueue error, got job=%v err=%v", job, err)
	}
	if _, err := store.GetByID(context.Background(), job.ID); err != nil {
		t.Fatalf("saved job was lost: %v", err)
	}
	if ids, err := store.ListPendingDeliveries(context.Background(), time.Now().Add(time.Minute), 10); err != nil || len(ids) != 1 || ids[0] != job.ID {
		t.Fatalf("delivery intent was not saved: %v, %v", ids, err)
	}
	shouldFail = false
	if _, err := svc.ReconcilePendingDeliveries(context.Background()); err != nil {
		t.Fatal(err)
	}
	if enqueues != 1 {
		t.Fatalf("expected one recovered delivery, got %d", enqueues)
	}
	if ids, err := store.ListPendingDeliveries(context.Background(), time.Now().Add(time.Minute), 10); err != nil || len(ids) != 0 {
		t.Fatalf("delivery intent was not cleared: %v, %v", ids, err)
	}
}

func TestReconcilePendingDeliveriesProgressesPastOldScanLimit(t *testing.T) {
	ctx := context.Background()
	store := models.NewInMemoryStore()
	const total = 2105
	for i := 0; i < total; i++ {
		job := jobs.NewJob("email", nil, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
		if err := store.SaveWithDelivery(ctx, job, true); err != nil {
			t.Fatal(err)
		}
	}
	enqueues := 0
	svc := newService(&mockQueue{enqueueFunc: func(_ context.Context, _ *jobs.Job) error {
		enqueues++
		return nil
	}}, store)
	for _, want := range []int{1000, 1000, 105} {
		got, err := svc.ReconcilePendingDeliveries(ctx)
		if err != nil || got != want {
			t.Fatalf("reconciled %d, want %d: %v", got, want, err)
		}
	}
	if enqueues != total {
		t.Fatalf("only %d of %d delivery intents were processed", enqueues, total)
	}
}

func TestReconcilePendingDeliveriesSkipsTerminalJob(t *testing.T) {
	ctx := context.Background()
	store := models.NewInMemoryStore()
	job := jobs.NewJob("email", nil, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
	if err := store.SaveWithDelivery(ctx, job, true); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateStatus(ctx, job.ID, jobs.StatusCompleted, ""); err != nil {
		t.Fatal(err)
	}
	svc := newService(&mockQueue{enqueueFunc: func(_ context.Context, _ *jobs.Job) error {
		t.Fatal("terminal job was enqueued again")
		return nil
	}}, store)
	if recovered, err := svc.ReconcilePendingDeliveries(ctx); err != nil || recovered != 0 {
		t.Fatalf("terminal reconciliation = %d, %v", recovered, err)
	}
	if ids, err := store.ListPendingDeliveries(ctx, time.Now().Add(time.Minute), 10); err != nil || len(ids) != 0 {
		t.Fatalf("terminal delivery intent remains: %v, %v", ids, err)
	}
}

func TestCreateJob_InvalidType(t *testing.T) {
	svc := newService(&mockQueue{}, models.NewInMemoryStore())

	_, err := svc.CreateJob(context.Background(), "invalid-type", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	if err == nil {
		t.Fatal("expected error for invalid job type")
	}
	if !errors.IsCode(err, errors.CodeInvalidArgument) {
		t.Fatalf("expected InvalidArgument error, got %v", err)
	}
}

func TestCreateJob_RejectsCrossTenantDependency(t *testing.T) {
	store := models.NewInMemoryStore()
	parent := jobs.NewJob("email", nil, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-b")
	if err := store.Save(context.Background(), parent); err != nil {
		t.Fatal(err)
	}
	svc := newService(&mockQueue{}, store)
	ctx := context.WithValue(context.Background(), middleware.ContextKeyTenantID, "tenant-a")
	_, err := svc.CreateJob(ctx, "email", map[string]interface{}{"to": "a@b.com"}, nil, "medium", 3, "", "", "", "", "", 60, 1, "", nil, "", []string{parent.ID}, "", 0)
	if err == nil || !errors.IsCode(err, errors.CodePermissionDenied) {
		t.Fatalf("expected cross-tenant dependency to be rejected, got %v", err)
	}
}

func TestCreateJob_RateLimited(t *testing.T) {
	store := models.NewInMemoryStore()
	q := &mockQueue{
		isAllowedFunc: func(_ context.Context, tenantID string) (bool, error) {
			return false, nil
		},
	}
	svc := newService(q, store)

	_, err := svc.CreateJob(context.Background(), "email", map[string]interface{}{"to": "a@b.com"}, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	if err == nil {
		t.Fatal("expected rate limit error")
	}
	if !errors.IsCode(err, errors.CodeTooManyRequests) {
		t.Fatalf("expected TooManyRequests error, got %v", err)
	}
}

func TestCreateJob_QueueFull(t *testing.T) {
	store := models.NewInMemoryStore()
	q := &mockQueue{
		sizeFunc: func(_ context.Context) (int64, error) {
			return 5, nil
		},
	}
	svc := New(q, store, slog.Default(), 5)

	_, err := svc.CreateJob(context.Background(), "email", map[string]interface{}{"to": "a@b.com"}, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	if err == nil {
		t.Fatal("expected queue full error")
	}
	if !errors.IsCode(err, errors.CodeQueueFull) {
		t.Fatalf("expected QueueFull error, got %v", err)
	}
}

func TestCreateJob_DefaultMaxRetries(t *testing.T) {
	store := models.NewInMemoryStore()
	svc := newService(&mockQueue{}, store)

	job, err := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 0, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if job.MaxRetries != 3 {
		t.Fatalf("expected default max retries of 3, got %d", job.MaxRetries)
	}
}

func TestCreateJob_FutureSchedule(t *testing.T) {
	store := models.NewInMemoryStore()
	svc := newService(&mockQueue{}, store)

	future := time.Now().Add(1 * time.Hour).UTC().Format(time.RFC3339)
	job, err := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", future, "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if job.RunAt.Before(time.Now()) {
		t.Fatal("expected RunAt to be in the future")
	}
}

func TestCreateJob_PastSchedule(t *testing.T) {
	svc := newService(&mockQueue{}, models.NewInMemoryStore())

	past := time.Now().Add(-1 * time.Hour).UTC().Format(time.RFC3339)
	_, err := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", past, "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	if err == nil {
		t.Fatal("expected error for past schedule")
	}
}

func TestCreateJob_Deduplication(t *testing.T) {
	store := models.NewInMemoryStore()
	svc := newService(&mockQueue{}, store)

	// First submission succeeds
	job1, err := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "dedup-test-key", nil, "", 0)
	if err != nil {
		t.Fatalf("expected first job with dedup key to succeed, got %v", err)
	}
	if job1 == nil || job1.DedupKey != "dedup-test-key" {
		t.Fatalf("expected job with dedup key, got %v", job1)
	}

	// Second submission with the same dedup key is rejected
	_, err = svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "dedup-test-key", nil, "", 0)
	if err == nil {
		t.Fatal("expected duplicate submission to fail")
	}
	if !errors.IsCode(err, errors.CodeConflict) {
		t.Fatalf("expected Conflict error for duplicate key, got %v", err)
	}

	// Submission with a different dedup key succeeds
	job2, err := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "dedup-other-key", nil, "", 0)
	if err != nil {
		t.Fatalf("expected different dedup key to succeed, got %v", err)
	}
	if job2.ID == job1.ID {
		t.Fatal("expected different job IDs")
	}
}

func TestGetJobStatus_Found(t *testing.T) {
	store := models.NewInMemoryStore()
	svc := newService(&mockQueue{}, store)

	created, _ := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	found, err := svc.GetJobStatus(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if found.ID != created.ID {
		t.Fatalf("expected job ID %s, got %s", created.ID, found.ID)
	}
}

func TestGetJobStatus_NotFound(t *testing.T) {
	svc := newService(&mockQueue{}, models.NewInMemoryStore())

	_, err := svc.GetJobStatus(context.Background(), "nonexistent-id")
	if err == nil {
		t.Fatal("expected error for nonexistent job")
	}
	if !errors.IsCode(err, errors.CodeNotFound) {
		t.Fatalf("expected NotFound error, got %v", err)
	}
}

func TestReplayJob(t *testing.T) {
	store := models.NewInMemoryStore()
	svc := newService(&mockQueue{}, store)

	created, _ := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	created.Status = jobs.StatusFailed
	store.Save(context.Background(), created)

	replayed, err := svc.ReplayJob(context.Background(), created.ID, "tenant-a")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if replayed.Status != jobs.StatusPending {
		t.Fatalf("expected status pending after replay, got %s", replayed.Status)
	}
	if replayed.Retries != 0 {
		t.Fatalf("expected retries reset to 0, got %d", replayed.Retries)
	}
}

func TestReplayJob_WrongTenant(t *testing.T) {
	store := models.NewInMemoryStore()
	svc := newService(&mockQueue{}, store)

	created, _ := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	created.Status = jobs.StatusFailed
	store.Save(context.Background(), created)

	_, err := svc.ReplayJob(context.Background(), created.ID, "tenant-b")
	if err == nil {
		t.Fatal("expected error for wrong tenant")
	}
	if !errors.IsCode(err, errors.CodePermissionDenied) {
		t.Fatalf("expected PermissionDenied error, got %v", err)
	}
}

func TestDeleteJob(t *testing.T) {
	store := models.NewInMemoryStore()
	svc := newService(&mockQueue{}, store)

	created, _ := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)

	err := svc.DeleteJob(context.Background(), created.ID, "tenant-a")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	_, err = store.GetByID(context.Background(), created.ID)
	if err == nil {
		t.Fatal("expected job to be deleted")
	}
}

func TestUpdateJobResult(t *testing.T) {
	store := models.NewInMemoryStore()
	q := &mockQueue{}
	svc := newService(q, store)

	created, _ := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)

	err := svc.UpdateJobResult(context.Background(), created.ID, jobs.StatusCompleted, "worker-1", "success")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	updated, _ := store.GetByID(context.Background(), created.ID)
	if updated.Status != jobs.StatusCompleted {
		t.Fatalf("expected status completed, got %s", updated.Status)
	}
}

func TestReconcileOrphanedJobs(t *testing.T) {
	store := models.NewInMemoryStore()
	svc := newService(&mockQueue{}, store)

	created, _ := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	created.Status = jobs.StatusProcessing
	created.ProcessedBy = "worker-1"
	store.Save(context.Background(), created)

	count, err := svc.ReconcileOrphanedJobs(context.Background(), "worker-1")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if count != 1 {
		t.Fatalf("expected 1 orphaned job, got %d", count)
	}

	reconciled, _ := store.GetByID(context.Background(), created.ID)
	if reconciled.Status != jobs.StatusPending {
		t.Fatalf("expected status pending after reconcile, got %s", reconciled.Status)
	}
}

func TestBulkPurgeDLQ(t *testing.T) {
	store := models.NewInMemoryStore()
	svc := newService(&mockQueue{}, store)

	old := time.Now().Add(-48 * time.Hour)
	recent := time.Now().Add(-1 * time.Hour)

	for i := 0; i < 3; i++ {
		job, _ := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
		job.Status = jobs.StatusFailed
		job.CreatedAt = old
		job.UpdatedAt = old
		store.Save(context.Background(), job)
		if job.Status == "failed" {
			store.MoveToDLQ(context.Background(), job.ID, "test")
		}
	}
	for i := 0; i < 2; i++ {
		job, _ := svc.CreateJob(context.Background(), "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
		job.Status = jobs.StatusFailed
		job.CreatedAt = recent
		job.UpdatedAt = recent
		store.Save(context.Background(), job)
		if job.Status == "failed" {
			store.MoveToDLQ(context.Background(), job.ID, "test")
		}
	}

	cutoff := time.Now().Add(-24 * time.Hour)
	count, err := svc.BulkPurgeDLQ(context.Background(), "", "", cutoff)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if count != 3 {
		t.Fatalf("expected 3 deleted jobs, got %d", count)
	}
}

func (m *mockQueue) ReconcileDeferredJobs(ctx context.Context) (int, error) { return 0, nil }

func (m *mockQueue) PublishCancellation(ctx context.Context, jobID string) error { return nil }
func (m *mockQueue) SubscribeCancellations(ctx context.Context) (<-chan string, error) {
	ch := make(chan string)
	return ch, nil
}

// Panic Button mocks
func (m *mockQueue) PauseJobType(ctx context.Context, jobType string) error  { return nil }
func (m *mockQueue) ResumeJobType(ctx context.Context, jobType string) error { return nil }
func (m *mockQueue) IsJobTypePaused(ctx context.Context, jobType string) (bool, error) {
	return false, nil
}
func (m *mockQueue) GetPausedJobTypes(ctx context.Context) ([]string, error) { return nil, nil }

func (m *mockQueue) DequeueBatch(ctx context.Context, max int) ([]*jobs.Job, error) {
	if max <= 0 {
		max = 1
	}
	job, err := m.Dequeue(ctx)
	if err != nil || job == nil {
		return nil, err
	}
	return []*jobs.Job{job}, nil
}

func TestJobService_CreateJob_TenantIsolation(t *testing.T) {
	store := models.NewInMemoryStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := &mockQueue{}
	svc := New(q, store, logger, 1000)

	// Case 1: Tenant A context, empty tenantID parameter -> assigned tenant-a
	ctxA := context.WithValue(context.Background(), middleware.ContextKeyTenantID, "tenant-a")
	job1, err := svc.CreateJob(ctxA, "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "", nil, "", nil, "", 0)
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if job1.TenantID != "tenant-a" {
		t.Fatalf("expected tenant-a, got %q", job1.TenantID)
	}

	// Case 2: Tenant A context, matching tenant-a parameter -> accepted
	job2, err := svc.CreateJob(ctxA, "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-a", nil, "", nil, "", 0)
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	if job2.TenantID != "tenant-a" {
		t.Fatalf("expected tenant-a, got %q", job2.TenantID)
	}

	// Case 3: Tenant A context, spoofing tenant-b -> rejected with permission denied
	_, err = svc.CreateJob(ctxA, "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-b", nil, "", nil, "", 0)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !errors.IsCode(err, errors.CodePermissionDenied) {
		t.Fatalf("expected CodePermissionDenied, got %v", err)
	}

	// Case 4: Operator context, submits for tenant-b -> accepted
	ctxOp := context.WithValue(context.Background(), middleware.ContextKeyTenantID, "operator")
	jobOp, err := svc.CreateJob(ctxOp, "email", nil, nil, "medium", 3, "", "", "", "", "", 60, 1, "tenant-b", nil, "", nil, "", 0)
	if err != nil {
		t.Fatalf("expected success for operator, got %v", err)
	}
	if jobOp.TenantID != "tenant-b" {
		t.Fatalf("expected tenant-b, got %q", jobOp.TenantID)
	}
}

func TestJobService_CreateJobBatch_TenantIsolation(t *testing.T) {
	store := models.NewInMemoryStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	q := &mockQueue{}
	svc := New(q, store, logger, 1000)

	ctxA := context.WithValue(context.Background(), middleware.ContextKeyTenantID, "tenant-a")

	// Case 1: Tenant A context, empty tenantID in batch -> all assigned tenant-a
	batchReqs := []struct {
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
	}{
		{Type: "email", Priority: "medium", TenantID: ""},
		{Type: "email", Priority: "medium", TenantID: "tenant-a"},
	}
	jobsOut, err := svc.CreateJobBatch(ctxA, batchReqs)
	if err != nil {
		t.Fatalf("expected success, got %v", err)
	}
	for i, j := range jobsOut {
		if j.TenantID != "tenant-a" {
			t.Fatalf("batch job %d expected tenant-a, got %q", i, j.TenantID)
		}
	}

	// Case 2: Tenant A context, one job has tenant-b -> rejected
	batchReqsSpoof := []struct {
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
	}{
		{Type: "email", Priority: "medium", TenantID: "tenant-a"},
		{Type: "email", Priority: "medium", TenantID: "tenant-b"},
	}
	_, err = svc.CreateJobBatch(ctxA, batchReqsSpoof)
	if err == nil {
		t.Fatal("expected error for spoofed batch member, got nil")
	}
	if !errors.IsCode(err, errors.CodePermissionDenied) {
		t.Fatalf("expected CodePermissionDenied, got %v", err)
	}

	// Case 3: a partially delivered batch identifies the failed member.
	call := 0
	q.enqueueFunc = func(_ context.Context, _ *jobs.Job) error {
		call++
		if call == 1 {
			return fmt.Errorf("redis unavailable")
		}
		return nil
	}
	jobsOut, err = svc.CreateJobBatch(ctxA, batchReqs)
	var deliveryErr *BatchEnqueueError
	if !stderrors.As(err, &deliveryErr) || len(jobsOut) != 2 {
		t.Fatalf("expected partial delivery with saved jobs, got jobs=%d err=%v", len(jobsOut), err)
	}
	if _, failed := deliveryErr.Failed[0]; !failed {
		t.Fatalf("expected first batch job to be marked unconfirmed: %v", deliveryErr.Failed)
	}

	// Batch admission must enforce the same controls as a single submission.
	batchReqs[1].Type = "unregistered"
	if _, err := svc.CreateJobBatch(ctxA, batchReqs); !errors.IsCode(err, errors.CodeInvalidArgument) {
		t.Fatalf("expected unsupported batch job type to be rejected, got %v", err)
	}
	batchReqs[1].Type = "email"

	svc.maxQueueSize = 1
	if _, err := svc.CreateJobBatch(ctxA, batchReqs); !errors.IsCode(err, errors.CodeQueueFull) {
		t.Fatalf("expected batch to exceed queue capacity, got %v", err)
	}
	svc.maxQueueSize = 1000

	allowedCalls := 0
	q.isAllowedFunc = func(_ context.Context, _ string) (bool, error) {
		allowedCalls++
		return allowedCalls == 1, nil
	}
	if _, err := svc.CreateJobBatch(ctxA, batchReqs); !errors.IsCode(err, errors.CodeTooManyRequests) {
		t.Fatalf("expected batch to exceed tenant rate limit, got %v", err)
	}
	if allowedCalls != 2 {
		t.Fatalf("expected rate check for both batch members, got %d", allowedCalls)
	}
	q.isAllowedFunc = func(_ context.Context, _ string) (bool, error) {
		return false, fmt.Errorf("redis down")
	}
	if _, err := svc.CreateJobBatch(ctxA, batchReqs); !errors.IsCode(err, errors.CodeInternal) {
		t.Fatalf("expected rate infrastructure failure to reject batch, got %v", err)
	}
	q.isAllowedFunc = nil
	q.enqueueFunc = nil
	batchReqs[0].ClientRef = "root"
	batchReqs[1].ClientRef = "child"
	batchReqs[1].DependsOnRefs = []string{"root"}
	created, err := svc.CreateJobBatch(ctxA, batchReqs)
	if err != nil || len(created) != 2 {
		t.Fatalf("expected graph batch to be created, jobs=%d err=%v", len(created), err)
	}
	if len(created[1].Dependencies) != 1 || created[1].Dependencies[0] != created[0].ID {
		t.Fatalf("batch dependency was not resolved: %v", created[1].Dependencies)
	}
	batchReqs[0].DependsOnRefs = []string{"child"}
	if _, err := svc.CreateJobBatch(ctxA, batchReqs); !errors.IsCode(err, errors.CodeInvalidArgument) {
		t.Fatalf("expected cyclic graph to be rejected, got %v", err)
	}
	batchReqs[0].DependsOnRefs = nil
	batchReqs[1].DependsOnRefs = []string{"missing"}
	if _, err := svc.CreateJobBatch(ctxA, batchReqs); !errors.IsCode(err, errors.CodeInvalidArgument) {
		t.Fatalf("expected unknown batch reference to be rejected, got %v", err)
	}
}

func TestUpdateRecurringSchedule(t *testing.T) {
	ctx := context.Background()
	store := models.NewInMemoryStore()
	svc := newService(&mockQueue{}, store)
	template := jobs.NewJob("test", map[string]interface{}{}, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
	template.Status = jobs.StatusRecurring
	template.CronExpr = "0 * * * *"
	if err := store.Save(ctx, template); err != nil {
		t.Fatal(err)
	}
	updated, err := svc.UpdateRecurringSchedule(ctx, template.ID, "*/5 * * * *")
	if err != nil || updated.CronExpr != "*/5 * * * *" || !updated.RunAt.After(time.Now().UTC()) {
		t.Fatalf("schedule not updated: job=%+v err=%v", updated, err)
	}
	stored, err := store.GetByID(ctx, template.ID)
	if err != nil || stored.CronExpr != updated.CronExpr || !stored.RunAt.Equal(updated.RunAt) {
		t.Fatalf("schedule not persisted: job=%+v err=%v", stored, err)
	}
	if _, err := svc.UpdateRecurringSchedule(ctx, template.ID, "not cron"); !errors.IsCode(err, errors.CodeInvalidArgument) {
		t.Fatalf("invalid cron accepted: %v", err)
	}
	template.Status = jobs.StatusPending
	if err := store.Save(ctx, template); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpdateRecurringSchedule(ctx, template.ID, "*/5 * * * *"); !errors.IsCode(err, errors.CodeInvalidArgument) {
		t.Fatalf("nonrecurring job accepted: %v", err)
	}
}
