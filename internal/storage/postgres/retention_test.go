package postgres

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestPurgeRetainedDataIsBoundedAndKeepsRecentRows(t *testing.T) {
	conn := os.Getenv("POSTGRES_CONN_STR")
	if conn == "" {
		t.Skip("POSTGRES_CONN_STR not set")
	}
	ctx := context.Background()
	pool := connectPool(t, conn)
	cleanTestDB(t, ctx, pool)
	if err := RunMigrations(ctx, pool, resolveRepoMigrationsDir(), nil); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-31 * 24 * time.Hour)
	recent := time.Now().UTC().Add(-time.Hour)
	for _, row := range []struct {
		id      string
		updated time.Time
	}{{"old-a", old}, {"old-b", old}, {"recent", recent}} {
		_, err := pool.Exec(ctx, `INSERT INTO jobs_archive (id, tenant_id, type, payload, status, priority, updated_at)
			VALUES ($1, 'tenant', 'email', '{}', 'completed', 'medium', $2)`, row.id, row.updated)
		if err != nil {
			t.Fatal(err)
		}
		_, err = pool.Exec(ctx, `INSERT INTO dead_letter_jobs
			(id, tenant_id, type, payload, status, priority, retries, max_retries, created_at, updated_at, run_at)
			VALUES ($1, 'tenant', 'email', '{}', 'failed', 'medium', 3, 3, $2, $2, $2)`, row.id, row.updated)
		if err != nil {
			t.Fatal(err)
		}
	}
	store := &PostgresStore{pool: pool}
	cutoff := time.Now().UTC().Add(-30 * 24 * time.Hour)
	for i := 0; i < 2; i++ {
		a, d, err := store.PurgeRetainedData(ctx, cutoff, 1)
		if err != nil || a != 1 || d != 1 {
			t.Fatalf("batch %d: archive=%d dlq=%d err=%v", i, a, d, err)
		}
	}
	a, d, err := store.PurgeRetainedData(ctx, cutoff, 1)
	if err != nil || a != 0 || d != 0 {
		t.Fatalf("recent row removed: archive=%d dlq=%d err=%v", a, d, err)
	}
}

func TestArchiveOldJobsPreservesCurrentColumns(t *testing.T) {
	conn := os.Getenv("POSTGRES_CONN_STR")
	if conn == "" {
		t.Skip("POSTGRES_CONN_STR not set")
	}
	ctx := context.Background()
	pool := connectPool(t, conn)
	cleanTestDB(t, ctx, pool)
	if err := RunMigrations(ctx, pool, resolveRepoMigrationsDir(), nil); err != nil {
		t.Fatal(err)
	}
	old := time.Now().UTC().Add(-8 * 24 * time.Hour).Truncate(time.Microsecond)
	_, err := pool.Exec(ctx, `INSERT INTO jobs
		(id, tenant_id, type, payload, status, priority, updated_at, dedup_key,
		 dependencies, shard_key, progress, cron_expr, expires_at)
		VALUES ('archive-me', 'tenant', 'email', '{}', 'completed', 'medium', $1,
		 'dedup-value', '["parent"]', 'shard-a', 0.75, '0 0 * * *', $2)`, old, old)
	if err != nil {
		t.Fatal(err)
	}
	store := &PostgresStore{pool: pool}
	count, err := store.ArchiveOldJobs(ctx, time.Now().UTC().Add(-7*24*time.Hour))
	if err != nil || count != 1 {
		t.Fatalf("archive count=%d err=%v", count, err)
	}
	var dedup, shard, cron string
	var progress float64
	var expires time.Time
	err = pool.QueryRow(ctx, `SELECT dedup_key, shard_key, progress, cron_expr, expires_at
		FROM jobs_archive WHERE id='archive-me'`).Scan(&dedup, &shard, &progress, &cron, &expires)
	if err != nil || dedup != "dedup-value" || shard != "shard-a" || cron != "0 0 * * *" || progress != 0.75 || !expires.Equal(old) {
		t.Fatalf("archived fields lost: dedup=%q shard=%q progress=%v cron=%q expires=%v err=%v", dedup, shard, progress, cron, expires, err)
	}
}
