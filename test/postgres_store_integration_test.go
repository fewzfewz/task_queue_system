package test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"task-queue-system/internal/jobs"
	"task-queue-system/internal/storage/postgres"
)

// resolveMigrationsDir returns an absolute path to db/migrations, searching
// upward from the test's working directory. `go test` runs each package from
// its own source directory, so a relative "db/migrations" would not resolve.
func resolveMigrationsDir() string {
	dir, err := os.Getwd()
	if err != nil {
		return "db/migrations"
	}
	for {
		candidate := filepath.Join(dir, "db", "migrations")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "db/migrations"
		}
		dir = parent
	}
}

func newPostgresStore(t *testing.T) (*postgres.PostgresStore, context.Context) {
	t.Helper()
	conn := os.Getenv("POSTGRES_CONN_STR")
	if conn == "" {
		t.Skip("POSTGRES_CONN_STR not set, skipping Postgres integration test")
	}
	if os.Getenv("POSTGRES_MIGRATIONS_DIR") == "" {
		_ = os.Setenv("POSTGRES_MIGRATIONS_DIR", resolveMigrationsDir())
	}
	ctx := context.Background()
	// Ensure the jobs table reflects the latest migration even if it was
	// created by an older schema in a previous run against this database.
	pool, err := pgxpool.New(ctx, conn)
	if err != nil {
		t.Fatalf("connect pool: %v", err)
	}
	_, _ = pool.Exec(ctx, `DROP TABLE IF EXISTS jobs, clients, jobs_archive, dead_letter_jobs, audit_logs, schema_migrations CASCADE`)
	pool.Close()
	store, err := postgres.New(ctx, conn)
	if err != nil {
		t.Skipf("Postgres not available: %v", err)
	}
	return store, ctx
}

// TestPostgresStoreIntegrationWorkflow exercises the basic save/enqueue/get/
// list workflow end to end. Every individual Store method has a dedicated,
// stricter test in postgres_store_test.go.
func TestPostgresStoreIntegrationWorkflow(t *testing.T) {
	store, ctx := newPostgresStore(t)
	defer store.Close()

	job := jobs.NewJob("test-success", map[string]interface{}{"hello": "world"}, nil, jobs.PriorityMedium, 3, time.Time{}, "", 30, 1, "tenant-int")
	if err := store.Save(ctx, job); err != nil {
		t.Fatalf("save failed: %v", err)
	}
	if err := store.Enqueue(ctx, job); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	got, err := store.GetByID(ctx, job.ID)
	if err != nil {
		t.Fatalf("get by id failed: %v", err)
	}
	if got == nil || got.ID != job.ID {
		t.Fatalf("expected job %s, got %#v", job.ID, got)
	}

	list, err := store.ListJobs(ctx, "tenant-int", "", "test-success", 10, 0)
	if err != nil {
		t.Fatalf("list jobs failed: %v", err)
	}
	if len(list) == 0 {
		t.Fatal("expected at least one job in list")
	}
}

func TestPostgresDeliveryOutboxAtomicBatch(t *testing.T) {
	store, ctx := newPostgresStore(t)
	defer store.Close()

	first := jobs.NewJob("email", nil, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
	second := jobs.NewJob("email", nil, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
	if err := store.SaveBatchWithDelivery(ctx, []*jobs.Job{first, second}, map[string]bool{first.ID: true}); err != nil {
		t.Fatal(err)
	}
	ids, err := store.ListPendingDeliveries(ctx, time.Now().Add(time.Minute), 10)
	if err != nil || len(ids) != 1 || ids[0] != first.ID {
		t.Fatalf("pending delivery = %v, %v", ids, err)
	}
	if err := store.MarkDeliveryConfirmed(ctx, first.ID); err != nil {
		t.Fatal(err)
	}

	duplicate := jobs.NewJob("email", nil, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
	if err := store.SaveBatchWithDelivery(ctx, []*jobs.Job{duplicate, duplicate}, map[string]bool{duplicate.ID: true}); err == nil {
		t.Fatal("expected duplicate batch to fail")
	}
	if _, err := store.GetByID(ctx, duplicate.ID); err == nil {
		t.Fatal("failed batch persisted a job outside its delivery transaction")
	}
	ids, err = store.ListPendingDeliveries(ctx, time.Now().Add(time.Minute), 10)
	if err != nil || len(ids) != 0 {
		t.Fatalf("failed batch left a delivery intent: %v, %v", ids, err)
	}
}

func TestPostgresPersistsRuntimeOptions(t *testing.T) {
	store, ctx := newPostgresStore(t)
	defer store.Close()

	first := jobs.NewJob("test", map[string]interface{}{}, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
	first.Paused = true
	first.DedupKey = "runtime-options-key"
	first.BackoffAlgorithm = jobs.BackoffLinear
	first.BackoffJitter = jobs.JitterFull
	if err := store.Save(ctx, first); err != nil {
		t.Fatal(err)
	}
	byKey, err := store.GetByDedupKey(ctx, first.DedupKey, first.TenantID)
	if err != nil || byKey.ID != first.ID {
		t.Fatalf("dedup lookup returned %+v, %v", byKey, err)
	}
	second := jobs.NewJob("test", map[string]interface{}{}, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
	second.Paused = true
	second.BackoffAlgorithm = jobs.BackoffFixed
	second.BackoffJitter = jobs.JitterEqual
	if err := store.SaveBatchWithDelivery(ctx, []*jobs.Job{second}, nil); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []*jobs.Job{first, second} {
		got, err := store.GetByID(ctx, expected.ID)
		if err != nil || got.Paused != expected.Paused || got.BackoffAlgorithm != expected.BackoffAlgorithm || got.BackoffJitter != expected.BackoffJitter {
			t.Fatalf("runtime options missing after get: got=%+v err=%v", got, err)
		}
	}
	list, err := store.ListJobs(ctx, "tenant-a", "", "test", 10, 0)
	if err != nil || len(list) != 2 {
		t.Fatalf("list runtime options: count=%d err=%v", len(list), err)
	}
	for _, got := range list {
		if !got.Paused || got.BackoffAlgorithm == "" || got.BackoffJitter == "" {
			t.Fatalf("runtime options missing after list: %+v", got)
		}
	}
	if err := store.MoveToDLQ(ctx, first.ID, "test failure"); err != nil {
		t.Fatal(err)
	}
	dead, err := store.GetFromDLQ(ctx, first.ID)
	if err != nil || !dead.Paused || dead.BackoffAlgorithm != jobs.BackoffLinear || dead.BackoffJitter != jobs.JitterFull {
		t.Fatalf("runtime options missing after DLQ move: dead=%+v err=%v", dead, err)
	}
}
