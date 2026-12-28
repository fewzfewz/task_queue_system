package postgres

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"task-queue-system/internal/storage/models"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestScopedCredentialStoreLifecycle(t *testing.T) {
	dsn := os.Getenv("POSTGRES_CONN_STR")
	if dsn == "" {
		t.Skip("set POSTGRES_CONN_STR for PostgreSQL integration")
	}
	ctx := context.Background()
	root, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	schema := fmt.Sprintf("scoped_keys_test_%d", time.Now().UnixNano())
	if _, err := root.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = root.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `CREATE TABLE clients (tenant_id TEXT, api_key_hash TEXT);
		CREATE TABLE client_api_credentials (
		id UUID PRIMARY KEY, tenant_id TEXT NOT NULL, name TEXT NOT NULL,
		key_hash TEXT NOT NULL UNIQUE, scopes TEXT[] NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(), expires_at TIMESTAMPTZ NOT NULL,
		revoked_at TIMESTAMPTZ)`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO clients VALUES ('tenant-a', 'legacy-hash')`); err != nil {
		t.Fatal(err)
	}
	store := &PostgresStore{pool: pool}
	credential := &models.ScopedCredential{
		ID: "11111111-1111-4111-8111-111111111111", TenantID: "tenant-a", Name: "producer",
		Scopes: []string{"jobs:write"}, ExpiresAt: time.Now().Add(time.Hour),
	}
	if err := store.CreateScopedCredential(ctx, credential, "hash-a"); err != nil {
		t.Fatal(err)
	}
	verified, err := store.VerifyScopedCredential(ctx, "hash-a")
	if err != nil || verified.TenantID != "tenant-a" || len(verified.Scopes) != 1 {
		t.Fatalf("verify: %#v %v", verified, err)
	}
	if err := store.RevokeScopedCredential(ctx, "wrong-tenant", credential.ID); err != models.ErrClientNotFound {
		t.Fatalf("cross-tenant revoke: %v", err)
	}
	if err := store.RevokeScopedCredential(ctx, "tenant-a", credential.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.VerifyScopedCredential(ctx, "hash-a"); err != models.ErrClientNotFound {
		t.Fatalf("revoked key verified: %v", err)
	}
}
