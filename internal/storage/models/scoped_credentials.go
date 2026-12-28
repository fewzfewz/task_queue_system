package models

import (
	"context"
	"fmt"
	"time"
)

// ScopedCredential is metadata for a tenant service key. Raw keys and hashes
// are deliberately excluded from list responses.
type ScopedCredential struct {
	ID        string     `json:"id"`
	TenantID  string     `json:"tenant_id"`
	Name      string     `json:"name"`
	Scopes    []string   `json:"scopes"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

// ScopedCredentialStore is implemented by PostgreSQL-backed stores. It is
// separate from Store so Redis-only installations cannot silently issue keys
// that disappear or bypass permission checks.
type ScopedCredentialStore interface {
	CreateScopedCredential(ctx context.Context, credential *ScopedCredential, keyHash string) error
	VerifyScopedCredential(ctx context.Context, keyHash string) (*ScopedCredential, error)
	ListScopedCredentials(ctx context.Context, tenantID string) ([]*ScopedCredential, error)
	RevokeScopedCredential(ctx context.Context, tenantID, id string) error
}

func (s *DualStore) scopedPrimary() (ScopedCredentialStore, error) {
	store, ok := s.Primary.(ScopedCredentialStore)
	if !ok {
		return nil, fmt.Errorf("dual_store: primary does not support scoped credentials")
	}
	return store, nil
}

func (s *DualStore) CreateScopedCredential(ctx context.Context, credential *ScopedCredential, keyHash string) error {
	store, err := s.scopedPrimary()
	if err != nil {
		return err
	}
	return store.CreateScopedCredential(ctx, credential, keyHash)
}

func (s *DualStore) VerifyScopedCredential(ctx context.Context, keyHash string) (*ScopedCredential, error) {
	store, err := s.scopedPrimary()
	if err != nil {
		return nil, err
	}
	return store.VerifyScopedCredential(ctx, keyHash)
}

func (s *DualStore) ListScopedCredentials(ctx context.Context, tenantID string) ([]*ScopedCredential, error) {
	store, err := s.scopedPrimary()
	if err != nil {
		return nil, err
	}
	return store.ListScopedCredentials(ctx, tenantID)
}

func (s *DualStore) RevokeScopedCredential(ctx context.Context, tenantID, id string) error {
	store, err := s.scopedPrimary()
	if err != nil {
		return err
	}
	return store.RevokeScopedCredential(ctx, tenantID, id)
}
