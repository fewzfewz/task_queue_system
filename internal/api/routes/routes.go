package routes

import (
	"log/slog"
	"net/http"
	"time"

	httpSwagger "github.com/swaggo/http-swagger/v2"

	_ "task-queue-system/docs"
	"task-queue-system/internal/api/handler"
	"task-queue-system/internal/api/middleware"
	"task-queue-system/internal/api/session"
	"task-queue-system/internal/config"
	"task-queue-system/internal/jobtypes"
	"task-queue-system/internal/queue"
	"task-queue-system/internal/service"
	"task-queue-system/internal/storage/models"
	"task-queue-system/internal/webhooks"
)

func NewRouter(q queue.Queue, store models.Store, logger *slog.Logger, cfg *config.Config, webhookStore *webhooks.WebhookStore, jobTypeStore *jobtypes.Store, sessionStores ...session.Store) http.Handler {
	svc := service.New(q, store, logger, cfg.MaxQueueSize)
	if webhookStore != nil {
		svc.SetWebhookStore(webhookStore)
	}
	if jobTypeStore != nil {
		svc.SetJobTypeStore(jobTypeStore)
	}

	var sessions session.Store
	if len(sessionStores) > 0 && sessionStores[0] != nil {
		sessions = sessionStores[0]
	} else {
		sessions = session.NewStore(time.Duration(cfg.SessionTTLSeconds) * time.Second)
	}

	h := handler.New(svc, logger, cfg.ApiKey, cfg.AdminUsername, cfg.AdminPassword, sessions, cfg.WorkerAddr, cfg.LoginRateLimit, cfg.RegisterRateLimit)
	h.SetTrustedProxyCIDRs(cfg.TrustedProxyCIDRs)
	if redisSessions, ok := sessions.(*session.RedisStore); ok {
		h.SetPublicLimiters(
			session.NewRedisLimiter(redisSessions.Client(), "task_queue:limit:login:", cfg.LoginRateLimit, time.Minute),
			session.NewRedisLimiter(redisSessions.Client(), "task_queue:limit:register:", cfg.RegisterRateLimit, time.Minute),
		)
	}
	h.SetReadonlyCredentials(cfg.ReadonlyUsername, cfg.ReadonlyPassword)
	h.SetOIDC(cfg)
	svc.SetSSEBroker(h.SSEBroker())
	if webhookStore != nil {
		h.SetWebhookStore(webhookStore)
	}
	if jobTypeStore != nil {
		h.SetJobTypeStore(jobTypeStore)
	}

	mux := http.NewServeMux()

	// ── Public routes ────────────────────────────────────────────────────────
	mux.HandleFunc("POST /api/v1/login", h.Login)
	mux.HandleFunc("GET /api/v1/oidc/login", h.StartOIDCLogin)
	mux.HandleFunc("GET /api/v1/oidc/callback", h.OIDCCallback)
	mux.HandleFunc("GET /api/v1/session", h.GetSession)
	mux.HandleFunc("GET /features", h.ServeFeaturesPage)
	mux.HandleFunc("GET /how-it-works", h.ServeHowItWorksPage)
	mux.HandleFunc("GET /use-cases", h.ServeUseCasesPage)
	mux.HandleFunc("GET /docs", h.ServeDocsPage)
	mux.HandleFunc("GET /docs/sdk", h.ServeSDKPage)
	mux.HandleFunc("GET /", h.ServeLandingPage) // public landing + registration
	mux.HandleFunc("GET /ui", h.ServeAppUI)     // operator dashboard
	mux.HandleFunc("GET /login", h.ServeLoginPage)
	mux.HandleFunc("GET /metrics", http.NotFound)
	mux.HandleFunc("GET /admin/dlq", h.ServeAdminDLQ)

	// ── Client Portal UI (auth handled client-side via localStorage) ──────────
	mux.HandleFunc("GET /client/register", h.ServeClientRegisterPage)
	mux.HandleFunc("GET /client/login", h.ServeClientLoginPage)
	mux.HandleFunc("GET /client/dashboard", h.ServeClientDashboard)

	// Public self-registration is optional. Operator registration remains
	// available when self-service onboarding is disabled.
	if cfg.PublicRegistrationEnabled {
		mux.HandleFunc("POST /api/v1/register", h.RegisterClient)
	}

	// ── Authenticated routes (API key or session cookie) ──────────────────────
	auth := middleware.RequireAuth(cfg, sessions, store)
	csrf := middleware.CSRFProtect()

	// clientRead registers an authenticated GET route accessible to any authenticated principal
	// (admin, tenant client, or viewer).
	clientRead := func(pattern, scope string, fn http.HandlerFunc) {
		var mw http.Handler = http.HandlerFunc(fn)
		if scope != "" {
			mw = middleware.RequireScope(scope)(mw)
		}
		mux.Handle(pattern, auth(mw))
	}

	// operatorRead registers an authenticated GET route restricted to operator/admin or viewer.
	// Tenant clients are rejected with 403 Forbidden.
	operatorRead := func(pattern string, fn http.HandlerFunc) {
		mw := middleware.RequireAnyRole(middleware.RoleAdmin, middleware.RoleViewer)(http.HandlerFunc(fn))
		mux.Handle(pattern, auth(mw))
	}

	// clientWrite registers an authenticated mutation route accessible to admin and tenant clients.
	clientWrite := func(pattern, scope string, fn http.HandlerFunc) {
		var mw http.Handler = middleware.RequireAnyRole(middleware.RoleAdmin, middleware.RoleTenantClient)(http.HandlerFunc(fn))
		mw = middleware.RequireScope(scope)(mw)
		mw = csrf(mw)
		mux.Handle(pattern, auth(mw))
	}

	// operatorWrite registers an authenticated mutation route strictly restricted to admin/operator.
	// Tenant clients and viewers are rejected with 403 Forbidden.
	operatorWrite := func(pattern string, fn http.HandlerFunc) {
		mw := middleware.RequireRole(middleware.RoleAdmin)(http.HandlerFunc(fn))
		mw = csrf(mw)
		mux.Handle(pattern, auth(mw))
	}

	clientRead("GET /jobs", middleware.ScopeJobsRead, h.ListJobs)
	clientRead("GET /jobs/{id}", middleware.ScopeJobsRead, h.GetJobStatus)
	clientRead("GET /api/v1/jobs/{id}", middleware.ScopeJobsRead, h.GetJobStatus)
	clientRead("GET /api/v1/jobs/{id}/deps", middleware.ScopeJobsRead, h.GetJobDeps)
	clientRead("GET /api/v1/stats", middleware.ScopeJobsRead, h.GetStats)
	clientRead("GET /workers", middleware.ScopeOperatorOnly, h.GetWorkers)
	clientRead("GET /events", middleware.ScopeEventsRead, h.JobEventsSSE)
	clientRead("GET /api/v1/events", middleware.ScopeEventsRead, h.JobEventsSSE)
	clientRead("GET /api/v1/dlq", middleware.ScopeJobsRead, h.ListFailedJobs)
	clientRead("GET /api/v1/dlq/{id}", middleware.ScopeJobsRead, h.GetFailedJobDetail)
	clientRead("GET /api/v1/circuit-breakers", middleware.ScopeOperatorOnly, h.GetCircuitBreakers)
	clientRead("GET /api/v1/rate-limits", middleware.ScopeOperatorOnly, h.GetRateLimits)
	clientRead("GET /api/v1/client/me", "", h.GetClientInfo)
	clientRead("GET /api/v1/job-types", middleware.ScopeOperatorOnly, h.ListJobTypes)

	operatorRead("GET /api/v1/clients", h.ListClients)
	operatorRead("GET /api/v1/audit-logs", h.ListAuditLogs)
	operatorRead("GET /api/v1/operator/external-workers/health", h.ListExternalWorkerHealth)
	operatorRead("GET /api/v1/operator/paused-queues", h.GetPausedQueues)

	clientWrite("POST /jobs", middleware.ScopeJobsWrite, h.CreateJob)
	clientWrite("POST /jobs/batch", middleware.ScopeJobsWrite, h.CreateJobBatch)
	clientWrite("PATCH /jobs/{id}/progress", middleware.ScopeJobsControl, h.UpdateJobProgress)
	clientWrite("POST /jobs/{id}/cancel", middleware.ScopeJobsControl, h.CancelJob)
	clientWrite("POST /jobs/{id}/pause", middleware.ScopeJobsControl, h.PauseJob)
	clientWrite("POST /jobs/{id}/resume", middleware.ScopeJobsControl, h.ResumeJob)
	clientWrite("PATCH /jobs/{id}/schedule", middleware.ScopeJobsControl, h.UpdateRecurringSchedule)
	clientWrite("POST /api/v1/dlq/{id}/replay", middleware.ScopeJobsControl, h.ReplayFailedJob)
	clientWrite("DELETE /api/v1/dlq/{id}", middleware.ScopeJobsControl, h.DeleteFailedJob)

	operatorWrite("DELETE /api/v1/dlq", h.BulkPurgeDLQ)
	operatorWrite("POST /api/v1/circuit-breakers/reset/{type}", h.ResetCircuitBreaker)
	operatorWrite("POST /api/v1/job-types", h.CreateJobType)
	operatorWrite("DELETE /api/v1/job-types/{name}", h.DeleteJobType)
	operatorWrite("PATCH /api/v1/job-types/{name}", h.UpdateJobType)
	operatorWrite("DELETE /api/v1/clients/{tenant_id}", h.RevokeClient)
	operatorWrite("POST /api/v1/clients/{tenant_id}/rotate", h.RotateClientKey)
	operatorWrite("POST /api/v1/clients", h.RegisterClient)
	operatorWrite("PUT /api/v1/clients/{tenant_id}/config", h.UpdateClientConfig)
	operatorWrite("POST /api/v1/clients/{tenant_id}/keys", h.CreateScopedKey)
	operatorRead("GET /api/v1/clients/{tenant_id}/keys", h.ListScopedKeys)
	operatorWrite("DELETE /api/v1/clients/{tenant_id}/keys/{id}", h.RevokeScopedKey)

	// Operator Panic Buttons
	operatorWrite("POST /api/v1/operator/queue/{type}/pause", h.PauseQueue)
	operatorWrite("POST /api/v1/operator/queue/{type}/resume", h.ResumeQueue)

	// Logout is CSRF-protected but available to any authenticated session.
	mux.Handle("POST /api/v1/logout", auth(csrf(http.HandlerFunc(h.Logout))))

	if webhookStore != nil {
		clientRead("GET /api/v1/webhooks", middleware.ScopeWebhooksManage, h.ListWebhooks)
		clientRead("GET /api/v1/webhooks/{id}", middleware.ScopeWebhooksManage, h.GetWebhook)
		clientRead("GET /api/v1/webhooks/{id}/deliveries", middleware.ScopeWebhooksManage, h.GetWebhookDeliveries)
		clientWrite("POST /api/v1/webhooks", middleware.ScopeWebhooksManage, h.RegisterWebhook)
		clientWrite("PUT /api/v1/webhooks/{id}", middleware.ScopeWebhooksManage, h.UpdateWebhook)
		clientWrite("DELETE /api/v1/webhooks/{id}", middleware.ScopeWebhooksManage, h.DeleteWebhook)
	}

	mux.HandleFunc("GET /swagger/", httpSwagger.Handler(
		httpSwagger.URL("/swagger/doc.json"),
	))

	return middleware.RequestLogger(logger)(mux)
}
