package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"task-queue-system/internal/api/session"
	"task-queue-system/internal/config"
	"task-queue-system/internal/storage/models"
)

// mockStore is a minimal Store that only implements RegisterClient / VerifyClient.
type mockStore struct {
	LogAuditActionFunc func(ctx context.Context, log *models.AuditLog) error
	ListAuditLogsFunc  func(ctx context.Context, limit, offset int) ([]*models.AuditLog, error)
	models.Store       // embed to satisfy the interface for unused methods
	clients            map[string]string
}

func newMockStore(clients map[string]string) *mockStore {
	return &mockStore{clients: clients}
}

func (m *mockStore) VerifyClient(_ context.Context, hash string) (string, error) {
	if t, ok := m.clients[hash]; ok {
		return t, nil
	}
	return "", models.ErrClientNotFound
}

func (m *mockStore) RegisterClient(_ context.Context, tenantID, hash string) error {
	m.clients[hash] = tenantID
	return nil
}

type scopedMockStore struct {
	*mockStore
	credential *models.ScopedCredential
	revoked    bool
}

func (m *scopedMockStore) CreateScopedCredential(context.Context, *models.ScopedCredential, string) error {
	return nil
}
func (m *scopedMockStore) ListScopedCredentials(context.Context, string) ([]*models.ScopedCredential, error) {
	return nil, nil
}
func (m *scopedMockStore) RevokeScopedCredential(context.Context, string, string) error {
	m.revoked = true
	return nil
}
func (m *scopedMockStore) VerifyScopedCredential(context.Context, string) (*models.ScopedCredential, error) {
	if m.revoked {
		return nil, models.ErrClientNotFound
	}
	return m.credential, nil
}

func TestScopedKeyAuthorizationAndImmediateRevocation(t *testing.T) {
	store := &scopedMockStore{mockStore: newMockStore(nil), credential: &models.ScopedCredential{
		TenantID: "tenant-a", Scopes: []string{ScopeJobsRead},
	}}
	h := RequireAuth(&config.Config{}, session.NewStore(time.Hour), store)(
		RequireScope(ScopeJobsRead)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if TenantIDFromContext(r.Context()) != "tenant-a" {
				t.Error("wrong tenant context")
			}
			w.WriteHeader(http.StatusOK)
		})))
	request := func(path string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("X-API-Key", "tq_scoped_test")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec.Code
	}
	if got := request("/jobs"); got != http.StatusOK {
		t.Fatalf("valid key: got %d", got)
	}
	store.revoked = true
	if got := request("/jobs"); got != http.StatusUnauthorized {
		t.Fatalf("revoked key: got %d", got)
	}
}

func TestScopedKeyScopeAndURLRestrictions(t *testing.T) {
	store := &scopedMockStore{mockStore: newMockStore(nil), credential: &models.ScopedCredential{
		TenantID: "tenant-a", Scopes: []string{ScopeJobsRead},
	}}
	auth := RequireAuth(&config.Config{}, session.NewStore(time.Hour), store)
	write := auth(RequireScope(ScopeJobsWrite)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	req := httptest.NewRequest(http.MethodPost, "/jobs", nil)
	req.Header.Set("X-API-Key", "tq_scoped_test")
	rec := httptest.NewRecorder()
	write.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("missing scope: got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/events?api_key=tq_scoped_test", nil)
	rec = httptest.NewRecorder()
	auth(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("scoped URL key must not authorize")
	})).ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("scoped URL key: got %d", rec.Code)
	}
}

// hashKey hashes a raw key the same way the middleware does.
func hashKey(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func TestRequireAuth_APIKey(t *testing.T) {
	rawKey := "test-key"

	// Pre-register the key in the mock store.
	sum := sha256.Sum256([]byte(rawKey))
	hashHex := hex.EncodeToString(sum[:])

	store := newMockStore(map[string]string{hashHex: "tenant-a"})
	cfg := &config.Config{}
	sessions := session.NewStore(time.Hour)

	h := RequireAuth(cfg, sessions, store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := RoleFromContext(r.Context()); got != RoleTenantClient {
			t.Errorf("expected role tenant_client, got %q", got)
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/jobs", nil)
	req.Header.Set("X-API-Key", rawKey)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
}

func TestRequireAuth_InvalidAPIKey(t *testing.T) {
	store := newMockStore(map[string]string{})
	cfg := &config.Config{}
	sessions := session.NewStore(time.Hour)

	h := RequireAuth(cfg, sessions, store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler should not run")
	}))

	req := httptest.NewRequest("GET", "/jobs", nil)
	req.Header.Set("X-API-Key", "unknown-key")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

func TestRequireAuth_SessionCookie(t *testing.T) {
	store := newMockStore(map[string]string{})
	cfg := &config.Config{}
	sessions := session.NewStore(time.Hour)
	sess, _ := sessions.Create("alice", RoleViewer)

	h := RequireAuth(cfg, sessions, store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := SessionFromContext(r.Context())
		if got == nil || got.ID != sess.ID {
			t.Error("expected session in context")
		}
		if RoleFromContext(r.Context()) != RoleViewer {
			t.Errorf("expected viewer role, got %q", RoleFromContext(r.Context()))
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/jobs", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: sess.ID})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
}

func TestRequireAuth_RejectsAnonymous(t *testing.T) {
	store := newMockStore(map[string]string{})
	cfg := &config.Config{}
	sessions := session.NewStore(time.Hour)
	h := RequireAuth(cfg, sessions, store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler should not run")
	}))

	req := httptest.NewRequest("GET", "/jobs", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

func TestRequireAuth_APIKeyQueryParam_SSE(t *testing.T) {
	rawKey := "tenant-key"
	store := newMockStore(map[string]string{hashKey(rawKey): "tenant-a"})
	cfg := &config.Config{}
	sessions := session.NewStore(time.Hour)

	h := RequireAuth(cfg, sessions, store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenantID, _ := r.Context().Value(ContextKeyTenantID).(string)
		if tenantID != "tenant-a" {
			t.Errorf("expected tenant tenant-a, got %q", tenantID)
		}
		if got := RoleFromContext(r.Context()); got != RoleTenantClient {
			t.Errorf("expected role tenant_client, got %q", got)
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/api/v1/events?api_key="+rawKey, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rec.Code)
	}
}

func TestRequireAuth_APIKeyQueryParam_RejectedOffSSE(t *testing.T) {
	rawKey := "tenant-key"
	store := newMockStore(map[string]string{hashKey(rawKey): "tenant-a"})
	cfg := &config.Config{}
	sessions := session.NewStore(time.Hour)

	h := RequireAuth(cfg, sessions, store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler should not run")
	}))

	// Query-param keys must NOT be honored on ordinary (non-SSE) routes.
	req := httptest.NewRequest("GET", "/jobs?api_key="+rawKey, nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

func TestRequireAuth_RejectsExpiredSession(t *testing.T) {
	store := newMockStore(map[string]string{})
	cfg := &config.Config{}
	sessions := session.NewStore(10 * time.Millisecond)
	sess, _ := sessions.Create("alice", RoleAdmin)

	h := RequireAuth(cfg, sessions, store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("handler should not run")
	}))

	time.Sleep(20 * time.Millisecond)
	req := httptest.NewRequest("GET", "/jobs", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookieName, Value: sess.ID})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("expected 401, got %d", rec.Code)
	}
}

func TestRequireAuth_MasterAPIKey(t *testing.T) {
	store := newMockStore(map[string]string{})
	cfg := &config.Config{ApiKey: "master-super-secret-key"}
	sessions := session.NewStore(time.Hour)

	h := RequireAuth(cfg, sessions, store)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := RoleFromContext(r.Context()); got != RoleAdmin {
			t.Errorf("expected role admin for master key, got %q", got)
		}
		if got := TenantIDFromContext(r.Context()); got != "operator" {
			t.Errorf("expected tenant operator for master key, got %q", got)
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/jobs", nil)
	req.Header.Set("X-API-Key", "master-super-secret-key")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("expected 200 for master API key, got %d", rec.Code)
	}
}

func TestRequireRole(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, "OK")
	})
	h := RequireRole(RoleAdmin)(inner)

	// Viewer is rejected on admin route
	ctxViewer := context.WithValue(context.Background(), ContextKeyRole, RoleViewer)
	reqViewer := httptest.NewRequest("POST", "/api/v1/operator/queue/email/pause", nil).WithContext(ctxViewer)
	recViewer := httptest.NewRecorder()
	h.ServeHTTP(recViewer, reqViewer)
	if recViewer.Code != http.StatusForbidden {
		t.Errorf("viewer on admin route: expected 403, got %d", recViewer.Code)
	}

	// Tenant client is rejected on admin route (privilege escalation prevention)
	ctxTenant := context.WithValue(context.Background(), ContextKeyRole, RoleTenantClient)
	reqTenant := httptest.NewRequest("POST", "/api/v1/operator/queue/email/pause", nil).WithContext(ctxTenant)
	recTenant := httptest.NewRecorder()
	h.ServeHTTP(recTenant, reqTenant)
	if recTenant.Code != http.StatusForbidden {
		t.Errorf("tenant client on admin route: expected 403, got %d", recTenant.Code)
	}

	// Admin is allowed on admin route
	ctxAdmin := context.WithValue(context.Background(), ContextKeyRole, RoleAdmin)
	reqAdmin := httptest.NewRequest("POST", "/api/v1/operator/queue/email/pause", nil).WithContext(ctxAdmin)
	recAdmin := httptest.NewRecorder()
	h.ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusOK {
		t.Errorf("admin on admin route: expected 200, got %d", recAdmin.Code)
	}
}

func TestRequireAnyRole(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	h := RequireAnyRole(RoleAdmin, RoleTenantClient)(inner)

	// Admin allowed
	reqAdmin := httptest.NewRequest("POST", "/jobs", nil).WithContext(
		context.WithValue(context.Background(), ContextKeyRole, RoleAdmin),
	)
	recAdmin := httptest.NewRecorder()
	h.ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusOK {
		t.Errorf("expected 200 for admin, got %d", recAdmin.Code)
	}

	// TenantClient allowed
	reqTenant := httptest.NewRequest("POST", "/jobs", nil).WithContext(
		context.WithValue(context.Background(), ContextKeyRole, RoleTenantClient),
	)
	recTenant := httptest.NewRecorder()
	h.ServeHTTP(recTenant, reqTenant)
	if recTenant.Code != http.StatusOK {
		t.Errorf("expected 200 for tenant client, got %d", recTenant.Code)
	}

	// Viewer forbidden
	reqViewer := httptest.NewRequest("POST", "/jobs", nil).WithContext(
		context.WithValue(context.Background(), ContextKeyRole, RoleViewer),
	)
	recViewer := httptest.NewRecorder()
	h.ServeHTTP(recViewer, reqViewer)
	if recViewer.Code != http.StatusForbidden {
		t.Errorf("expected 403 for viewer, got %d", recViewer.Code)
	}
}

func TestCSRFProtect(t *testing.T) {
	sessions := session.NewStore(time.Hour)
	sess, _ := sessions.Create("alice", RoleAdmin)

	withSession := func(method, csrfHeader string) *http.Request {
		ctx := context.WithValue(context.Background(), ContextKeySession, sess)
		ctx = context.WithValue(ctx, ContextKeyAuthType, AuthTypeSession)
		req := httptest.NewRequest(method, "/jobs", nil).WithContext(ctx)
		if csrfHeader != "" {
			req.Header.Set("X-CSRF-Token", csrfHeader)
		}
		return req
	}

	run := func(req *http.Request) int {
		rec := httptest.NewRecorder()
		CSRFProtect()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})).ServeHTTP(rec, req)
		return rec.Code
	}

	if code := run(withSession(http.MethodPost, sess.CSRF)); code != http.StatusOK {
		t.Errorf("valid CSRF token: expected 200, got %d", code)
	}
	if code := run(withSession(http.MethodPost, "wrong")); code != http.StatusForbidden {
		t.Errorf("invalid CSRF token: expected 403, got %d", code)
	}
	if code := run(withSession(http.MethodPost, "")); code != http.StatusForbidden {
		t.Errorf("missing CSRF token: expected 403, got %d", code)
	}
	// GET is never CSRF-checked.
	if code := run(withSession(http.MethodGet, "")); code != http.StatusOK {
		t.Errorf("GET without CSRF: expected 200, got %d", code)
	}
}

func TestCSRFProtect_SkipsAPIKey(t *testing.T) {
	ctx := context.WithValue(context.Background(), ContextKeyAuthType, AuthTypeAPIKey)
	req := httptest.NewRequest("POST", "/jobs", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	CSRFProtect()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("API-key mutation without CSRF: expected 200, got %d", rec.Code)
	}
}

func (m *mockStore) LogAuditAction(ctx context.Context, log *models.AuditLog) error {
	if m.LogAuditActionFunc != nil {
		return m.LogAuditActionFunc(ctx, log)
	}
	return nil
}
func (m *mockStore) ListAuditLogs(ctx context.Context, limit, offset int) ([]*models.AuditLog, error) {
	if m.ListAuditLogsFunc != nil {
		return m.ListAuditLogsFunc(ctx, limit, offset)
	}
	return nil, nil
}
