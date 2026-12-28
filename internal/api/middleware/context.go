package middleware

import (
	"context"

	"task-queue-system/internal/api/session"
)

type ContextKey string

const (
	ContextKeyTenantID ContextKey = "tenant_id"
	ContextKeyScopes   ContextKey = "scopes"
	ContextKeySession  ContextKey = "session"
	ContextKeyAuthType ContextKey = "auth_type"
	ContextKeyRole     ContextKey = "role"
)

// Auth types stored under ContextKeyAuthType.
const (
	AuthTypeAPIKey  = "api_key"
	AuthTypeSession = "session"
)

// Roles assigned to authenticated principals.
const (
	RoleAdmin        = "admin"
	RoleOperator     = "admin"         // Alias for operator
	RoleTenantClient = "tenant_client" // Authenticated machine tenant API key
	RoleViewer       = "viewer"        // Read-only session
)

// Service-key scopes apply only to newly issued scoped tenant credentials.
const (
	ScopeJobsRead       = "jobs:read"
	ScopeJobsWrite      = "jobs:write"
	ScopeJobsControl    = "jobs:control"
	ScopeEventsRead     = "events:read"
	ScopeWebhooksManage = "webhooks:manage"
	ScopeOperatorOnly   = "operator:only" // cannot be issued to a tenant key
)

func ValidCredentialScope(scope string) bool {
	switch scope {
	case ScopeJobsRead, ScopeJobsWrite, ScopeJobsControl, ScopeEventsRead, ScopeWebhooksManage:
		return true
	default:
		return false
	}
}

// SessionFromContext returns the authenticated session, if any.
func SessionFromContext(ctx context.Context) *session.Session {
	s, _ := ctx.Value(ContextKeySession).(*session.Session)
	return s
}

// RoleFromContext returns the authenticated principal's role.
func RoleFromContext(ctx context.Context) string {
	role, _ := ctx.Value(ContextKeyRole).(string)
	return role
}

// TenantIDFromContext returns the tenant associated with the authenticated principal.
func TenantIDFromContext(ctx context.Context) string {
	tenantID, _ := ctx.Value(ContextKeyTenantID).(string)
	return tenantID
}

// AuthTypeFromContext returns how the request was authenticated (api_key or session).
func AuthTypeFromContext(ctx context.Context) string {
	authType, _ := ctx.Value(ContextKeyAuthType).(string)
	return authType
}

// IsClientTenant reports whether the tenant belongs to a registered API-key client.
func IsClientTenant(tenantID string) bool {
	return tenantID != "" && tenantID != "operator"
}
