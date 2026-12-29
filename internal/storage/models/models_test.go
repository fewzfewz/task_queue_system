package models

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"task-queue-system/internal/jobs"
)

func TestRedisStoreListJobsAndQueueLengths(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("skipping Redis-backed store test: local TCP listeners are not permitted in this environment")
	}
	_ = ln.Close()

	mr, err := miniredis.Run()
	if err != nil {
		t.Skip("skipping Redis-backed store test: miniredis could not start in this environment")
	}
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	store := NewRedisStore(rdb)
	ctx := context.Background()

	now := time.Now().UTC()
	jobsToSave := []*jobs.Job{
		{
			ID:         "job-1",
			Type:       "email",
			Status:     jobs.StatusPending,
			Priority:   jobs.PriorityMedium,
			TenantID:   "tenant-a",
			CreatedAt:  now.Add(-3 * time.Minute),
			UpdatedAt:  now.Add(-3 * time.Minute),
			RunAt:      now,
			MaxRetries: 3,
		},
		{
			ID:         "job-2",
			Type:       "email",
			Status:     jobs.StatusCompleted,
			Priority:   jobs.PriorityMedium,
			TenantID:   "tenant-a",
			CreatedAt:  now.Add(-2 * time.Minute),
			UpdatedAt:  now.Add(-2 * time.Minute),
			RunAt:      now,
			MaxRetries: 3,
		},
		{
			ID:         "job-3",
			Type:       "image",
			Status:     jobs.StatusPending,
			Priority:   jobs.PriorityHigh,
			TenantID:   "tenant-b",
			CreatedAt:  now.Add(-1 * time.Minute),
			UpdatedAt:  now.Add(-1 * time.Minute),
			RunAt:      now,
			MaxRetries: 3,
		},
	}

	for _, j := range jobsToSave {
		if err := store.Save(ctx, j); err != nil {
			t.Fatalf("failed to save job %s: %v", j.ID, err)
		}
	}

	list, err := store.ListJobs(ctx, "tenant-a", "", "email", 10, 0)
	if err != nil {
		t.Fatalf("ListJobs failed: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("expected 2 jobs for tenant-a/email, got %d", len(list))
	}
	if list[0].ID != "job-2" || list[1].ID != "job-1" {
		t.Fatalf("expected newest-first ordering, got %s then %s", list[0].ID, list[1].ID)
	}

	paged, err := store.ListJobs(ctx, "", "", "", 1, 1)
	if err != nil {
		t.Fatalf("paged ListJobs failed: %v", err)
	}
	if len(paged) != 1 {
		t.Fatalf("expected 1 job in paged result, got %d", len(paged))
	}

	lengths, err := store.GetQueueLengths(ctx)
	if err != nil {
		t.Fatalf("GetQueueLengths failed: %v", err)
	}
	if lengths["email"]["tenant-a"] != 1 {
		t.Fatalf("expected 1 pending email job for tenant-a, got %d", lengths["email"]["tenant-a"])
	}
	if lengths["image"]["tenant-b"] != 1 {
		t.Fatalf("expected 1 pending image job for tenant-b, got %d", lengths["image"]["tenant-b"])
	}
	if _, ok := lengths["email"]["tenant-b"]; ok {
		t.Fatalf("did not expect pending email jobs for tenant-b")
	}
}

func TestDeliveryOutboxRedisAndMemory(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	stores := map[string]Store{
		"memory": NewInMemoryStore(),
		"redis":  NewRedisStore(rdb),
	}
	for name, store := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			outbox := store.(DeliveryOutbox)
			job := jobs.NewJob("email", nil, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
			if err := outbox.SaveWithDelivery(ctx, job, true); err != nil {
				t.Fatal(err)
			}
			if _, err := store.GetByID(ctx, job.ID); err != nil {
				t.Fatalf("job was not saved: %v", err)
			}
			ids, err := outbox.ListPendingDeliveries(ctx, time.Now().Add(time.Minute), 10)
			if err != nil || len(ids) != 1 || ids[0] != job.ID {
				t.Fatalf("pending delivery = %v, %v", ids, err)
			}
			if count, err := outbox.CountPendingDeliveries(ctx); err != nil || count != 1 {
				t.Fatalf("pending count = %d, %v", count, err)
			}
			if err := outbox.MarkDeliveryConfirmed(ctx, job.ID); err != nil {
				t.Fatal(err)
			}
			ids, err = outbox.ListPendingDeliveries(ctx, time.Now().Add(time.Minute), 10)
			if err != nil || len(ids) != 0 {
				t.Fatalf("confirmed delivery still pending: %v, %v", ids, err)
			}
			if count, err := outbox.CountPendingDeliveries(ctx); err != nil || count != 0 {
				t.Fatalf("confirmed pending count = %d, %v", count, err)
			}
		})
	}
}

func TestRedisDeliveryOutboxBackfillsLegacyPendingJobs(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	store := NewRedisStore(rdb)
	ctx := context.Background()
	legacy := jobs.NewJob("email", nil, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
	recurring := jobs.NewJob("email", nil, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
	recurring.Status = jobs.StatusRecurring
	if err := store.Save(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, recurring); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := store.BackfillLegacyDeliveries(ctx); err != nil {
			t.Fatal(err)
		}
	}
	ids, err := store.ListPendingDeliveries(ctx, time.Now().Add(time.Minute), 10)
	if err != nil || len(ids) != 1 || ids[0] != legacy.ID {
		t.Fatalf("backfilled deliveries = %v, %v", ids, err)
	}
}

func TestSearchJobsFiltersAndPaginatesAcrossStores(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	stores := map[string]Store{"memory": NewInMemoryStore(), "redis": NewRedisStore(rdb)}
	now := time.Now().UTC()
	for name, store := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			for i, item := range []struct{ id, tenant, text string }{
				{"job-old", "tenant-a", "Report ready"},
				{"job-new", "tenant-a", "Monthly report"},
				{"job-other", "tenant-b", "Secret report"},
			} {
				job := &jobs.Job{ID: item.id, Type: "notify", TenantID: item.tenant, Payload: map[string]interface{}{"message": item.text}, Status: jobs.StatusPending, CreatedAt: now.Add(time.Duration(i) * time.Minute), UpdatedAt: now}
				if err := store.Save(ctx, job); err != nil {
					t.Fatal(err)
				}
			}
			filter := JobFilter{TenantID: "tenant-a", SearchQuery: "REPORT", Limit: 1, Offset: 0}
			first, err := store.SearchJobs(ctx, filter)
			if err != nil || len(first) != 1 || first[0].ID != "job-new" {
				t.Fatalf("first page = %+v, %v", first, err)
			}
			filter.Offset = 1
			second, err := store.SearchJobs(ctx, filter)
			if err != nil || len(second) != 1 || second[0].ID != "job-old" {
				t.Fatalf("second page = %+v, %v", second, err)
			}
			count, err := store.CountJobs(ctx, filter)
			if err != nil || count != 2 {
				t.Fatalf("matching count = %d, %v", count, err)
			}
		})
	}
}

func TestRedisStoreDependentJobsBecomeReadyAfterParentsComplete(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	store := NewRedisStore(rdb)
	ctx := context.Background()
	now := time.Now().UTC()
	parentA := &jobs.Job{ID: "parent-a", TenantID: "tenant-a", Type: "email", Status: jobs.StatusPending, CreatedAt: now}
	parentB := &jobs.Job{ID: "parent-b", TenantID: "tenant-a", Type: "email", Status: jobs.StatusPending, CreatedAt: now}
	child := &jobs.Job{ID: "child", TenantID: "tenant-a", Type: "email", Status: jobs.StatusPending, Dependencies: []string{parentA.ID, parentB.ID}, CreatedAt: now, RunAt: now}
	for _, job := range []*jobs.Job{parentA, parentB, child} {
		if err := store.Save(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	dependents, err := store.GetDependentJobs(ctx, parentA.ID)
	if err != nil || len(dependents) != 1 || dependents[0].ID != child.ID {
		t.Fatalf("expected child of parent-a, got %v, error %v", dependents, err)
	}
	if err := store.UpdateStatus(ctx, parentA.ID, jobs.StatusCompleted, ""); err != nil {
		t.Fatal(err)
	}
	ready, err := store.GetReadyDAGJobs(ctx, 10)
	if err != nil || len(ready) != 0 {
		t.Fatalf("child should wait for both parents, got %v, error %v", ready, err)
	}
	if err := store.UpdateStatus(ctx, parentB.ID, jobs.StatusCompleted, ""); err != nil {
		t.Fatal(err)
	}
	ready, err = store.GetReadyDAGJobs(ctx, 10)
	if err != nil || len(ready) != 1 || ready[0].ID != child.ID {
		t.Fatalf("expected ready child, got %v, error %v", ready, err)
	}
}

func TestRedisStore_IsDedupKeyTaken(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("skipping Redis-backed store test: local TCP listeners are not permitted in this environment")
	}
	_ = ln.Close()

	mr, err := miniredis.Run()
	if err != nil {
		t.Skip("skipping Redis-backed store test: miniredis could not start in this environment")
	}
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	store := NewRedisStore(rdb)
	ctx := context.Background()

	t.Run("Empty dedup key is never taken", func(t *testing.T) {
		taken, err := store.IsDedupKeyTaken(ctx, "", "tenant-1")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if taken {
			t.Fatalf("expected empty dedup key to not be taken")
		}
	})

	t.Run("First submission succeeds and repeated submission is rejected", func(t *testing.T) {
		dedupKey := "order-123"
		tenant := "tenant-a"

		// A precheck must not claim the key before the job is saved.
		taken, err := store.IsDedupKeyTaken(ctx, dedupKey, tenant)
		if err != nil {
			t.Fatalf("first submission failed: %v", err)
		}
		if taken {
			t.Fatalf("expected first submission to be accepted (taken=false), got taken=true")
		}
		job := jobs.NewJob("test", map[string]interface{}{}, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, tenant)
		job.DedupKey = dedupKey
		if err := store.SaveWithDelivery(ctx, job, true); err != nil {
			t.Fatal(err)
		}

		// 2. Second submission: must be taken (rejected duplicate)
		taken, err = store.IsDedupKeyTaken(ctx, dedupKey, tenant)
		if err != nil {
			t.Fatalf("second submission failed: %v", err)
		}
		if !taken {
			t.Fatalf("expected duplicate submission to be rejected (taken=true), got taken=false")
		}
	})

	t.Run("Expiration behavior resets deduplication after TTL", func(t *testing.T) {
		dedupKey := "expiring-key"
		tenant := "tenant-a"

		taken, err := store.IsDedupKeyTaken(ctx, dedupKey, tenant)
		if err != nil || taken {
			t.Fatalf("initial submission failed: taken=%v, err=%v", taken, err)
		}
		job := jobs.NewJob("test", map[string]interface{}{}, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, tenant)
		job.DedupKey = dedupKey
		if err := store.SaveWithDelivery(ctx, job, true); err != nil {
			t.Fatal(err)
		}

		// Verify TTL is configured (within ~24 hours)
		key := "dedup:" + tenant + ":" + dedupKey
		ttl := mr.TTL(key)
		if ttl <= 0 || ttl > 24*time.Hour {
			t.Fatalf("expected TTL around 24h, got %v", ttl)
		}

		// Fast forward past TTL
		mr.FastForward(25 * time.Hour)

		// After expiration, should be available again
		taken, err = store.IsDedupKeyTaken(ctx, dedupKey, tenant)
		if err != nil {
			t.Fatalf("post-expiration submission failed: %v", err)
		}
		if taken {
			t.Fatalf("expected key to be available again after TTL expiration, got taken=true")
		}
	})

	t.Run("Different deduplication keys and tenant isolation", func(t *testing.T) {
		// Different keys for same tenant
		taken1, err := store.IsDedupKeyTaken(ctx, "key-alpha", "tenant-x")
		if err != nil || taken1 {
			t.Fatalf("key-alpha failed: taken=%v, err=%v", taken1, err)
		}

		taken2, err := store.IsDedupKeyTaken(ctx, "key-beta", "tenant-x")
		if err != nil || taken2 {
			t.Fatalf("key-beta failed: taken=%v, err=%v", taken2, err)
		}

		// Same key for different tenants must not collide
		takenOtherTenant, err := store.IsDedupKeyTaken(ctx, "key-alpha", "tenant-y")
		if err != nil || takenOtherTenant {
			t.Fatalf("key-alpha for tenant-y failed: taken=%v, err=%v", takenOtherTenant, err)
		}

		// Saving each job claims its tenant-scoped key.
		for _, pair := range []struct{ tenant, key string }{{"tenant-x", "key-alpha"}, {"tenant-x", "key-beta"}, {"tenant-y", "key-alpha"}} {
			job := jobs.NewJob("test", map[string]interface{}{}, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, pair.tenant)
			job.DedupKey = pair.key
			if err := store.SaveWithDelivery(ctx, job, true); err != nil {
				t.Fatal(err)
			}
		}
		// Verify repeated submissions for each are rejected
		takenAlphaRepeat, _ := store.IsDedupKeyTaken(ctx, "key-alpha", "tenant-x")
		if !takenAlphaRepeat {
			t.Fatalf("expected key-alpha for tenant-x to be taken")
		}
		takenBetaRepeat, _ := store.IsDedupKeyTaken(ctx, "key-beta", "tenant-x")
		if !takenBetaRepeat {
			t.Fatalf("expected key-beta for tenant-x to be taken")
		}
		takenOtherTenantRepeat, _ := store.IsDedupKeyTaken(ctx, "key-alpha", "tenant-y")
		if !takenOtherTenantRepeat {
			t.Fatalf("expected key-alpha for tenant-y to be taken")
		}
	})

	t.Run("Concurrent submissions allow only one winner", func(t *testing.T) {
		dedupKey := "concurrent-key"
		tenant := "tenant-c"
		const concurrency = 25

		var wg sync.WaitGroup
		var successCount int64
		var duplicateCount int64
		var errCount int64

		start := make(chan struct{})

		for i := 0; i < concurrency; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				job := jobs.NewJob("test", map[string]interface{}{}, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, tenant)
				job.DedupKey = dedupKey
				err := store.SaveWithDelivery(ctx, job, true)
				if err == nil {
					atomic.AddInt64(&successCount, 1)
				} else if strings.Contains(err.Error(), "duplicate key") {
					atomic.AddInt64(&duplicateCount, 1)
				} else {
					atomic.AddInt64(&errCount, 1)
				}
			}()
		}

		close(start)
		wg.Wait()

		if errCount != 0 {
			t.Fatalf("expected 0 errors, got %d", errCount)
		}
		if successCount != 1 {
			t.Fatalf("expected exactly 1 successful claim, got %d", successCount)
		}
		if duplicateCount != concurrency-1 {
			t.Fatalf("expected %d duplicates rejected, got %d", concurrency-1, duplicateCount)
		}
	})

	t.Run("Rejected batch leaves no partial jobs or dedup claims", func(t *testing.T) {
		first := jobs.NewJob("test", map[string]interface{}{}, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-batch")
		first.DedupKey = "same"
		second := jobs.NewJob("test", map[string]interface{}{}, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-batch")
		second.DedupKey = "same"
		if err := store.SaveBatchWithDelivery(ctx, []*jobs.Job{first, second}, nil); err == nil {
			t.Fatal("expected duplicate batch to fail")
		}
		if taken, err := store.IsDedupKeyTaken(ctx, "same", "tenant-batch"); err != nil || taken {
			t.Fatalf("rejected batch claimed dedup key: taken=%v err=%v", taken, err)
		}
		if _, err := store.GetByID(ctx, first.ID); err == nil {
			t.Fatal("rejected batch saved first member")
		}
	})

	t.Run("Propagates Redis errors", func(t *testing.T) {
		// Create client pointing to invalid address
		badClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
		badStore := NewRedisStore(badClient)

		// Use short timeout context so test fails fast
		errCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()

		taken, err := badStore.IsDedupKeyTaken(errCtx, "err-key", "tenant-err")
		if err == nil {
			t.Fatalf("expected error from bad Redis client, got nil")
		}
		if taken {
			t.Fatalf("expected taken=false on error, got true")
		}
		_ = badClient.Close()
	})
}

func TestRedisStore_DLQ(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("skipping Redis-backed store test: local TCP listeners are not permitted in this environment")
	}
	_ = ln.Close()

	mr, err := miniredis.Run()
	if err != nil {
		t.Skip("skipping Redis-backed store test: miniredis could not start in this environment")
	}
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	store := NewRedisStore(rdb)
	ctx := context.Background()

	t.Run("MoveToDLQ transitions job from active store to DLQ", func(t *testing.T) {
		job := &jobs.Job{
			ID:        "job-dlq-1",
			Type:      "email",
			Status:    jobs.StatusProcessing,
			TenantID:  "tenant-a",
			CreatedAt: time.Now().UTC().Add(-10 * time.Minute),
			UpdatedAt: time.Now().UTC().Add(-5 * time.Minute),
		}
		if err := store.Save(ctx, job); err != nil {
			t.Fatalf("Save failed: %v", err)
		}

		// Move to DLQ
		err := store.MoveToDLQ(ctx, job.ID, "database timeout")
		if err != nil {
			t.Fatalf("MoveToDLQ failed: %v", err)
		}

		// Must no longer exist in active store
		_, err = store.GetByID(ctx, job.ID)
		if !errors.Is(err, ErrJobNotFound) {
			t.Fatalf("expected ErrJobNotFound in active store, got %v", err)
		}

		// Must exist in DLQ with failed status and error reason
		dlqJob, err := store.GetFromDLQ(ctx, job.ID)
		if err != nil {
			t.Fatalf("GetFromDLQ failed: %v", err)
		}
		if dlqJob.Status != jobs.StatusFailed {
			t.Fatalf("expected status %s, got %s", jobs.StatusFailed, dlqJob.Status)
		}
		if dlqJob.Payload["_error_reason"] != "database timeout" {
			t.Fatalf("expected error reason 'database timeout', got %v", dlqJob.Payload["_error_reason"])
		}
		if len(dlqJob.ErrorHistory) == 0 || dlqJob.ErrorHistory[0].Error != "database timeout" {
			t.Fatalf("expected error in ErrorHistory, got %v", dlqJob.ErrorHistory)
		}

		// Idempotent: moving again should succeed
		if err := store.MoveToDLQ(ctx, job.ID, "repeat"); err != nil {
			t.Fatalf("idempotent MoveToDLQ failed: %v", err)
		}
	})

	t.Run("MoveToDLQ returns ErrJobNotFound for non-existent job", func(t *testing.T) {
		err := store.MoveToDLQ(ctx, "non-existent-id", "error")
		if !errors.Is(err, ErrJobNotFound) {
			t.Fatalf("expected ErrJobNotFound, got %v", err)
		}
	})

	t.Run("Count and List with tenant and type filtering", func(t *testing.T) {
		now := time.Now().UTC()
		jobsToAdd := []*jobs.Job{
			{ID: "j-1", Type: "email", TenantID: "tenant-a", CreatedAt: now.Add(-3 * time.Minute), UpdatedAt: now.Add(-3 * time.Minute)},
			{ID: "j-2", Type: "image", TenantID: "tenant-a", CreatedAt: now.Add(-2 * time.Minute), UpdatedAt: now.Add(-2 * time.Minute)},
			{ID: "j-3", Type: "email", TenantID: "tenant-b", CreatedAt: now.Add(-1 * time.Minute), UpdatedAt: now.Add(-1 * time.Minute)},
		}
		for _, j := range jobsToAdd {
			_ = store.Save(ctx, j)
			if err := store.MoveToDLQ(ctx, j.ID, "fail"); err != nil {
				t.Fatalf("MoveToDLQ failed: %v", err)
			}
		}

		// Total count (including job-dlq-1 = 4 total)
		totalCount, err := store.CountDLQ(ctx, "", "")
		if err != nil {
			t.Fatalf("CountDLQ failed: %v", err)
		}
		if totalCount != 4 {
			t.Fatalf("expected total count 4, got %d", totalCount)
		}

		// Filter by tenant-a
		tenantACount, err := store.CountDLQ(ctx, "tenant-a", "")
		if err != nil || tenantACount != 3 {
			t.Fatalf("expected tenant-a count 3, got %d, err: %v", tenantACount, err)
		}

		// Filter by tenant-b
		tenantBCount, err := store.CountDLQ(ctx, "tenant-b", "")
		if err != nil || tenantBCount != 1 {
			t.Fatalf("expected tenant-b count 1, got %d, err: %v", tenantBCount, err)
		}

		// Filter by tenant-a and type email
		tenantAEmailCount, err := store.CountDLQ(ctx, "tenant-a", "email")
		if err != nil || tenantAEmailCount != 2 {
			t.Fatalf("expected tenant-a email count 2, got %d, err: %v", tenantAEmailCount, err)
		}

		// List with ordering (newest first)
		listTenantA, err := store.ListDLQ(ctx, "tenant-a", "", 10, 0)
		if err != nil {
			t.Fatalf("ListDLQ failed: %v", err)
		}
		if len(listTenantA) != 3 {
			t.Fatalf("expected 3 jobs in list, got %d", len(listTenantA))
		}
		if listTenantA[0].ID != "j-2" || listTenantA[1].ID != "j-1" {
			t.Fatalf("expected newest-first ordering (j-2 then j-1), got %s, %s", listTenantA[0].ID, listTenantA[1].ID)
		}

		// Pagination: limit 1, offset 1
		paged, err := store.ListDLQ(ctx, "tenant-a", "", 1, 1)
		if err != nil {
			t.Fatalf("ListDLQ paged failed: %v", err)
		}
		if len(paged) != 1 || paged[0].ID != "j-1" {
			t.Fatalf("expected j-1 in paged result, got %v", paged)
		}
	})

	t.Run("DeleteFromDLQ removes specific job", func(t *testing.T) {
		err := store.DeleteFromDLQ(ctx, "j-3")
		if err != nil {
			t.Fatalf("DeleteFromDLQ failed: %v", err)
		}

		// Confirm it's gone
		_, err = store.GetFromDLQ(ctx, "j-3")
		if !errors.Is(err, ErrJobNotFound) {
			t.Fatalf("expected ErrJobNotFound after delete, got %v", err)
		}

		// Deleting again returns ErrJobNotFound
		err = store.DeleteFromDLQ(ctx, "j-3")
		if !errors.Is(err, ErrJobNotFound) {
			t.Fatalf("expected ErrJobNotFound on second delete, got %v", err)
		}
	})

	t.Run("DeleteDLQBefore bulk purges expired DLQ entries", func(t *testing.T) {
		// Populate DLQ with 1 old job (updated 10m ago)
		oldTime := time.Now().UTC().Add(-10 * time.Minute)
		oldJob := &jobs.Job{
			ID:        "old-dlq-job",
			Type:      "email",
			TenantID:  "tenant-a",
			Status:    jobs.StatusFailed,
			CreatedAt: oldTime,
			UpdatedAt: oldTime,
		}
		dataOld, _ := json.Marshal(oldJob)
		_ = rdb.HSet(ctx, dlqStoreKey, oldJob.ID, dataOld)

		cutoff := time.Now().UTC().Add(-4 * time.Minute)
		deleted, err := store.DeleteDLQBefore(ctx, "tenant-a", "", cutoff)
		if err != nil {
			t.Fatalf("DeleteDLQBefore failed: %v", err)
		}
		if deleted != 1 {
			t.Fatalf("expected 1 job deleted before cutoff, got %d", deleted)
		}

		// Verify old-dlq-job is gone
		_, err = store.GetFromDLQ(ctx, "old-dlq-job")
		if !errors.Is(err, ErrJobNotFound) {
			t.Fatalf("expected old-dlq-job to be deleted")
		}

		// Verify j-1 and j-2 still exist
		_, err = store.GetFromDLQ(ctx, "j-1")
		if err != nil {
			t.Fatalf("expected j-1 to still exist: %v", err)
		}
		_, err = store.GetFromDLQ(ctx, "j-2")
		if err != nil {
			t.Fatalf("expected j-2 to still exist: %v", err)
		}
	})

	t.Run("Propagates Redis errors on DLQ operations", func(t *testing.T) {
		badClient := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1"})
		badStore := NewRedisStore(badClient)
		errCtx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
		defer cancel()

		if err := badStore.MoveToDLQ(errCtx, "err-id", "err"); err == nil {
			t.Fatal("expected error on MoveToDLQ with bad client")
		}
		if _, err := badStore.ListDLQ(errCtx, "", "", 10, 0); err == nil {
			t.Fatal("expected error on ListDLQ with bad client")
		}
		if _, err := badStore.CountDLQ(errCtx, "", ""); err == nil {
			t.Fatal("expected error on CountDLQ with bad client")
		}
		if _, err := badStore.GetFromDLQ(errCtx, "err-id"); err == nil {
			t.Fatal("expected error on GetFromDLQ with bad client")
		}
		if err := badStore.DeleteFromDLQ(errCtx, "err-id"); err == nil {
			t.Fatal("expected error on DeleteFromDLQ with bad client")
		}
		if _, err := badStore.DeleteDLQBefore(errCtx, "", "", time.Now()); err == nil {
			t.Fatal("expected error on DeleteDLQBefore with bad client")
		}
		_ = badClient.Close()
	})

	t.Run("Scalable DLQ pagination and batch deletion under volume", func(t *testing.T) {
		now := time.Now().UTC()
		const scaleTotal = 600

		// Seed 600 jobs across tenants and types with distinct timestamps
		for i := 0; i < scaleTotal; i++ {
			tID := "tenant-alpha"
			if i%2 == 1 {
				tID = "tenant-beta"
			}
			jType := "email"
			if i%3 == 0 {
				jType = "webhook"
			}
			created := now.Add(time.Duration(-scaleTotal+i) * time.Second)
			j := &jobs.Job{
				ID:        fmt.Sprintf("scale-dlq-%04d", i),
				Type:      jType,
				TenantID:  tID,
				Status:    jobs.StatusFailed,
				CreatedAt: created,
				UpdatedAt: created,
			}
			b, _ := json.Marshal(j)
			_ = rdb.HSet(ctx, dlqStoreKey, j.ID, string(b))
		}

		// CountDLQ for tenant-alpha (i % 2 == 0: 300 jobs)
		alphaCount, err := store.CountDLQ(ctx, "tenant-alpha", "")
		if err != nil {
			t.Fatalf("CountDLQ failed: %v", err)
		}
		if alphaCount != 300 {
			t.Fatalf("expected 300 jobs for tenant-alpha, got %d", alphaCount)
		}

		// ListDLQ first page (limit 5, offset 0) for tenant-alpha
		page1, err := store.ListDLQ(ctx, "tenant-alpha", "", 5, 0)
		if err != nil {
			t.Fatalf("ListDLQ page1 failed: %v", err)
		}
		if len(page1) != 5 {
			t.Fatalf("expected 5 jobs on page1, got %d", len(page1))
		}
		// Newest should be scale-dlq-0598
		if page1[0].ID != "scale-dlq-0598" {
			t.Fatalf("expected newest job to be scale-dlq-0598, got %s", page1[0].ID)
		}

		// ListDLQ second page (limit 5, offset 5)
		page2, err := store.ListDLQ(ctx, "tenant-alpha", "", 5, 5)
		if err != nil {
			t.Fatalf("ListDLQ page2 failed: %v", err)
		}
		if len(page2) != 5 {
			t.Fatalf("expected 5 jobs on page2, got %d", len(page2))
		}
		// 5th previous even index: 598 - 10 = 588
		if page2[0].ID != "scale-dlq-0588" {
			t.Fatalf("expected page2[0] to be scale-dlq-0588, got %s", page2[0].ID)
		}

		// Delete before cutoff for tenant-alpha (older than 300 seconds ago: first 150 even jobs)
		cutoff := now.Add(-300 * time.Second)
		deleted, err := store.DeleteDLQBefore(ctx, "tenant-alpha", "", cutoff)
		if err != nil {
			t.Fatalf("DeleteDLQBefore failed: %v", err)
		}
		if deleted != 150 {
			t.Fatalf("expected 150 jobs deleted for tenant-alpha before cutoff, got %d", deleted)
		}

		// Remaining tenant-alpha jobs should be 150
		remAlpha, err := store.CountDLQ(ctx, "tenant-alpha", "")
		if err != nil {
			t.Fatalf("CountDLQ post-delete failed: %v", err)
		}
		if remAlpha != 150 {
			t.Fatalf("expected 150 remaining tenant-alpha jobs, got %d", remAlpha)
		}
	})
}

func TestRedisStore_GetQueueLengths_Transitions(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("skipping Redis-backed store test: local TCP listeners are not permitted in this environment")
	}
	_ = ln.Close()

	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("failed to start miniredis: %v", err)
	}
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	store := NewRedisStore(rdb)
	ctx := context.Background()

	// Initial check: empty queue lengths
	lengths, err := store.GetQueueLengths(ctx)
	if err != nil {
		t.Fatalf("initial GetQueueLengths failed: %v", err)
	}
	if len(lengths) != 0 {
		t.Fatalf("expected empty lengths, got %v", lengths)
	}

	// 1. Create two pending jobs for tenant-a (type: email), one for tenant-b (type: image)
	j1 := &jobs.Job{ID: "j-1", Type: "email", TenantID: "tenant-a", Status: jobs.StatusPending}
	j2 := &jobs.Job{ID: "j-2", Type: "email", TenantID: "tenant-a", Status: jobs.StatusPending}
	j3 := &jobs.Job{ID: "j-3", Type: "image", TenantID: "tenant-b", Status: jobs.StatusPending}
	for _, j := range []*jobs.Job{j1, j2, j3} {
		if err := store.Save(ctx, j); err != nil {
			t.Fatalf("failed to save job %s: %v", j.ID, err)
		}
	}

	lengths, err = store.GetQueueLengths(ctx)
	if err != nil {
		t.Fatalf("GetQueueLengths failed: %v", err)
	}
	if lengths["email"]["tenant-a"] != 2 {
		t.Fatalf("expected 2 pending email jobs for tenant-a, got %d", lengths["email"]["tenant-a"])
	}
	if lengths["image"]["tenant-b"] != 1 {
		t.Fatalf("expected 1 pending image job for tenant-b, got %d", lengths["image"]["tenant-b"])
	}

	// 2. Transition j1 from Pending to Processing via UpdateStatus
	if err := store.UpdateStatus(ctx, "j-1", jobs.StatusProcessing, "w-1"); err != nil {
		t.Fatalf("UpdateStatus failed: %v", err)
	}
	lengths, err = store.GetQueueLengths(ctx)
	if err != nil {
		t.Fatalf("GetQueueLengths failed: %v", err)
	}
	if lengths["email"]["tenant-a"] != 1 {
		t.Fatalf("expected 1 pending email job for tenant-a after j1 started processing, got %d", lengths["email"]["tenant-a"])
	}

	// 3. Complete j2 via UpdateResult
	if err := store.UpdateResult(ctx, "j-2", jobs.StatusCompleted, "w-1", "ok"); err != nil {
		t.Fatalf("UpdateResult failed: %v", err)
	}
	lengths, err = store.GetQueueLengths(ctx)
	if err != nil {
		t.Fatalf("GetQueueLengths failed: %v", err)
	}
	if _, ok := lengths["email"]["tenant-a"]; ok {
		t.Fatalf("expected 0 pending email jobs for tenant-a, got %d", lengths["email"]["tenant-a"])
	}
	if lengths["image"]["tenant-b"] != 1 {
		t.Fatalf("expected 1 pending image job for tenant-b, got %d", lengths["image"]["tenant-b"])
	}

	// 4. Retry j1: transition from Processing back to Pending via Save
	j1.Status = jobs.StatusPending
	if err := store.Save(ctx, j1); err != nil {
		t.Fatalf("Save (retry) failed: %v", err)
	}
	lengths, err = store.GetQueueLengths(ctx)
	if err != nil {
		t.Fatalf("GetQueueLengths failed: %v", err)
	}
	if lengths["email"]["tenant-a"] != 1 {
		t.Fatalf("expected 1 pending email job for tenant-a after retry, got %d", lengths["email"]["tenant-a"])
	}

	// 5. Delete j3 via DeleteJob
	if err := store.DeleteJob(ctx, "j-3"); err != nil {
		t.Fatalf("DeleteJob failed: %v", err)
	}
	lengths, err = store.GetQueueLengths(ctx)
	if err != nil {
		t.Fatalf("GetQueueLengths failed: %v", err)
	}
	if _, ok := lengths["image"]["tenant-b"]; ok {
		t.Fatalf("expected image/tenant-b to be removed after deletion")
	}
}

func BenchmarkRedisStore_GetQueueLengths(b *testing.B) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		b.Skip("skipping Redis benchmark: local TCP listeners are not permitted in this environment")
	}
	_ = ln.Close()

	mr, err := miniredis.Run()
	if err != nil {
		b.Fatalf("failed to start miniredis: %v", err)
	}
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	defer rdb.Close()
	store := NewRedisStore(rdb)
	ctx := context.Background()

	// Seed 50,000 completed/processed jobs in jobStoreKey
	pipe := rdb.Pipeline()
	dummyPayload := []byte(`{"id":"dummy","status":"completed","type":"email","tenant_id":"tenant-a"}`)
	for i := 0; i < 50000; i++ {
		pipe.HSet(ctx, jobStoreKey, fmt.Sprintf("job-%d", i), dummyPayload)
		if i%5000 == 0 {
			_, _ = pipe.Exec(ctx)
			pipe = rdb.Pipeline()
		}
	}
	_, _ = pipe.Exec(ctx)

	// Seed 10 pending jobs via Save (which updates queueLengthsKey)
	for i := 0; i < 10; i++ {
		_ = store.Save(ctx, &jobs.Job{
			ID:       fmt.Sprintf("pending-%d", i),
			Type:     "email",
			TenantID: "tenant-a",
			Status:   jobs.StatusPending,
		})
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		lengths, err := store.GetQueueLengths(ctx)
		if err != nil {
			b.Fatalf("GetQueueLengths failed: %v", err)
		}
		if lengths["email"]["tenant-a"] != 10 {
			b.Fatalf("unexpected count: %v", lengths)
		}
	}
}
