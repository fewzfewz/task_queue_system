package postgres

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"task-queue-system/internal/storage/models"
)

var _ models.ScopedCredentialStore = (*PostgresStore)(nil)

func (s *PostgresStore) CreateScopedCredential(ctx context.Context, credential *models.ScopedCredential, keyHash string) error {
	err := s.pool.QueryRow(ctx, `
		INSERT INTO client_api_credentials (id, tenant_id, name, key_hash, scopes, expires_at)
		SELECT $1::uuid, tenant_id, $3, $4, $5, $6
		FROM clients WHERE tenant_id = $2 LIMIT 1
		RETURNING created_at`, credential.ID, credential.TenantID, credential.Name, keyHash,
		credential.Scopes, credential.ExpiresAt).Scan(&credential.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return models.ErrClientNotFound
	}
	return err
}

func (s *PostgresStore) VerifyScopedCredential(ctx context.Context, keyHash string) (*models.ScopedCredential, error) {
	var credential models.ScopedCredential
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, tenant_id, name, scopes, created_at, expires_at
		FROM client_api_credentials
		WHERE key_hash = $1 AND revoked_at IS NULL AND expires_at > NOW()`, keyHash).
		Scan(&credential.ID, &credential.TenantID, &credential.Name, &credential.Scopes,
			&credential.CreatedAt, &credential.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, models.ErrClientNotFound
	}
	if err != nil {
		return nil, err
	}
	return &credential, nil
}

func (s *PostgresStore) ListScopedCredentials(ctx context.Context, tenantID string) ([]*models.ScopedCredential, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, tenant_id, name, scopes, created_at, expires_at, revoked_at
		FROM client_api_credentials WHERE tenant_id = $1
		ORDER BY created_at DESC, id DESC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	credentials := make([]*models.ScopedCredential, 0)
	for rows.Next() {
		var credential models.ScopedCredential
		if err := rows.Scan(&credential.ID, &credential.TenantID, &credential.Name,
			&credential.Scopes, &credential.CreatedAt, &credential.ExpiresAt, &credential.RevokedAt); err != nil {
			return nil, err
		}
		credentials = append(credentials, &credential)
	}
	return credentials, rows.Err()
}

func (s *PostgresStore) RevokeScopedCredential(ctx context.Context, tenantID, id string) error {
	command, err := s.pool.Exec(ctx, `
		UPDATE client_api_credentials SET revoked_at = NOW()
		WHERE id = $1::uuid AND tenant_id = $2 AND revoked_at IS NULL`, id, tenantID)
	if err != nil {
		return err
	}
	if command.RowsAffected() == 0 {
		return models.ErrClientNotFound
	}
	return nil
}
