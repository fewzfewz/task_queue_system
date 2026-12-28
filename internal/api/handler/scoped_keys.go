package handler

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"task-queue-system/internal/api/middleware"
	"task-queue-system/internal/storage/models"
)

func (h *JobHandler) scopedCredentialStore(w http.ResponseWriter) models.ScopedCredentialStore {
	store, ok := h.service.Store().(models.ScopedCredentialStore)
	if !ok {
		middleware.SendJSONError(w, http.StatusNotImplemented, "NOT_IMPLEMENTED", "scoped credentials require PostgreSQL as the job store")
		return nil
	}
	return store
}

// CreateScopedKey issues a one-time tenant service key with explicit scopes.
func (h *JobHandler) CreateScopedKey(w http.ResponseWriter, r *http.Request) {
	store := h.scopedCredentialStore(w)
	if store == nil {
		return
	}
	var req struct {
		Name      string   `json:"name"`
		Scopes    []string `json:"scopes"`
		ExpiresAt string   `json:"expires_at"`
	}
	if err := h.readJSON(w, r, &req); err != nil {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 128 || len(req.Scopes) == 0 || req.ExpiresAt == "" {
		middleware.SendJSONError(w, http.StatusBadRequest, "BAD_REQUEST", "name, scopes and expires_at are required")
		return
	}
	expiresAt, err := time.Parse(time.RFC3339, req.ExpiresAt)
	if err != nil || expiresAt.Before(time.Now().Add(time.Minute)) || expiresAt.After(time.Now().Add(365*24*time.Hour)) {
		middleware.SendJSONError(w, http.StatusBadRequest, "BAD_REQUEST", "expires_at must be between one minute and one year from now")
		return
	}
	seen := make(map[string]bool, len(req.Scopes))
	for _, scope := range req.Scopes {
		if !middleware.ValidCredentialScope(scope) || seen[scope] {
			middleware.SendJSONError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid or duplicate scope")
			return
		}
		seen[scope] = true
	}
	sort.Strings(req.Scopes)
	keyBytes := make([]byte, 32)
	if _, err := rand.Read(keyBytes); err != nil {
		middleware.SendJSONError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to create key")
		return
	}
	rawKey := "tq_scoped_" + hex.EncodeToString(keyBytes)
	sum := sha256.Sum256([]byte(rawKey))
	credential := &models.ScopedCredential{
		ID: uuid.NewString(), TenantID: r.PathValue("tenant_id"), Name: name,
		Scopes: req.Scopes, ExpiresAt: expiresAt.UTC(),
	}
	if err := store.CreateScopedCredential(r.Context(), credential, hex.EncodeToString(sum[:])); err != nil {
		if errors.Is(err, models.ErrClientNotFound) {
			middleware.SendJSONError(w, http.StatusNotFound, "NOT_FOUND", "tenant not found")
			return
		}
		h.logger.Error("failed to create scoped credential", "error", err)
		middleware.SendJSONError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to create key")
		return
	}
	h.auditLog(r.Context(), "create_scoped_key", "client_api_credential", credential.ID, credential.TenantID)
	w.Header().Set("Cache-Control", "no-store")
	h.writeJSON(w, http.StatusCreated, map[string]any{"credential": credential, "api_key": rawKey})
}

func (h *JobHandler) ListScopedKeys(w http.ResponseWriter, r *http.Request) {
	store := h.scopedCredentialStore(w)
	if store == nil {
		return
	}
	credentials, err := store.ListScopedCredentials(r.Context(), r.PathValue("tenant_id"))
	if err != nil {
		h.logger.Error("failed to list scoped credentials", "error", err)
		middleware.SendJSONError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to list keys")
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"credentials": credentials})
}

func (h *JobHandler) RevokeScopedKey(w http.ResponseWriter, r *http.Request) {
	store := h.scopedCredentialStore(w)
	if store == nil {
		return
	}
	id := r.PathValue("id")
	if _, err := uuid.Parse(id); err != nil {
		middleware.SendJSONError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid key ID")
		return
	}
	if err := store.RevokeScopedCredential(r.Context(), r.PathValue("tenant_id"), id); err != nil {
		if errors.Is(err, models.ErrClientNotFound) {
			middleware.SendJSONError(w, http.StatusNotFound, "NOT_FOUND", "key not found")
			return
		}
		h.logger.Error("failed to revoke scoped credential", "error", err)
		middleware.SendJSONError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "failed to revoke key")
		return
	}
	h.auditLog(r.Context(), "revoke_scoped_key", "client_api_credential", id, r.PathValue("tenant_id"))
	w.WriteHeader(http.StatusNoContent)
}
