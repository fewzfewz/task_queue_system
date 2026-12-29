// Package handler provides the HTTP handlers for the task-queue API.
package handler

import (
	"context"

	"github.com/google/uuid"

	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	"task-queue-system/internal/api/dto"
	"task-queue-system/internal/api/middleware"
	"task-queue-system/internal/api/session"
	"task-queue-system/internal/config"
	apperr "task-queue-system/internal/errors"
	"task-queue-system/internal/jobs"
	"task-queue-system/internal/jobtypes"
	"task-queue-system/internal/service"
	"task-queue-system/internal/sse"
	"task-queue-system/internal/storage/models"
	"task-queue-system/internal/webhooks"
)

// JobHandler holds the dependencies for the job-related HTTP handlers.
type JobHandler struct {
	service           *service.JobService
	webhookStore      *webhooks.WebhookStore
	jobTypeStore      *jobtypes.Store
	sseBroker         *sse.Broker
	logger            *slog.Logger
	apiKey            string
	adminUsername     string
	adminPassword     string
	readonlyUsername  string
	readonlyPassword  string
	sessions          session.Store
	loginLimiter      session.Limiter
	registerLimiter   session.Limiter
	trustedProxyCIDRs string
	oidcClient        *oidcClient
	oidcRequireSSO    bool
	workerAddr        string
	sseCheckInterval  time.Duration
}

func (h *JobHandler) SetPublicLimiters(login, register session.Limiter) {
	h.loginLimiter, h.registerLimiter = login, register
}

func (h *JobHandler) SetTrustedProxyCIDRs(raw string) { h.trustedProxyCIDRs = raw }

// maxRequestBodyBytes defines the default 1MB payload ingestion limit to prevent DoS.
const maxRequestBodyBytes = 1 << 20 // 1 MB (1048576 bytes)

func (h *JobHandler) readJSON(w http.ResponseWriter, r *http.Request, dst interface{}) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	defer r.Body.Close()

	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			h.writeError(w, http.StatusRequestEntityTooLarge, apperr.CodePayloadTooLarge, "request body exceeds 1MB limit")
			return err
		}
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "invalid JSON body: "+err.Error())
		return err
	}
	return nil
}

// New creates a JobHandler. The session store backs the operator UI login; the
// worker address is used to proxy circuit-breaker access through the API.
func New(svc *service.JobService, logger *slog.Logger, apiKey, adminUsername, adminPassword string, sessions session.Store, workerAddr string, loginRateLimit, registerRateLimit int) *JobHandler {
	return &JobHandler{
		service:          svc,
		sseBroker:        sse.NewBroker(logger.With("component", "sse")),
		logger:           logger,
		apiKey:           apiKey,
		adminUsername:    adminUsername,
		adminPassword:    adminPassword,
		sessions:         sessions,
		loginLimiter:     session.NewLoginLimiter(loginRateLimit, time.Minute),
		registerLimiter:  session.NewLoginLimiter(registerRateLimit, time.Minute),
		workerAddr:       workerAddr,
		sseCheckInterval: 15 * time.Second,
	}
}

// SetReadonlyCredentials enables an optional viewer-only login account.
func (h *JobHandler) SetReadonlyCredentials(username, password string) {
	h.readonlyUsername = username
	h.readonlyPassword = password
}

// SetOIDC enables operator login through a configured OpenID Connect provider.
func (h *JobHandler) SetOIDC(cfg *config.Config) {
	h.oidcRequireSSO = cfg.OIDCRequireSSO
	if cfg.OIDCIssuerURL != "" {
		h.oidcClient = newOIDCClient(cfg)
	}
}

// SSEBroker returns the SSE broker for wiring into other components.
func (h *JobHandler) SSEBroker() *sse.Broker { return h.sseBroker }

// SetWebhookStore attaches the persistent webhook store for CRUD endpoints.
func (h *JobHandler) SetWebhookStore(ws *webhooks.WebhookStore) {
	h.webhookStore = ws
}

// SetJobTypeStore attaches the dynamic job type registry.
func (h *JobHandler) SetJobTypeStore(jts *jobtypes.Store) {
	h.jobTypeStore = jts
	if h.service != nil {
		h.service.SetJobTypeStore(jts)
	}
}

// CreateJob handles POST /jobs.
//
// @Summary      Create a new job
// @Description  Submits a job to the queue for asynchronous execution.
// @Tags         jobs
// @Accept       json
// @Produce      json
// @Param        request  body      dto.CreateJobRequest  true  "Job Creation Request"
// @Success      201      {object}  dto.JobResponse
// @Failure      400      {object}  dto.ErrorResponse
// @Failure      500      {object}  dto.ErrorResponse
// @Router       /jobs [post]
func (h *JobHandler) CreateJob(w http.ResponseWriter, r *http.Request) {
	// ── Parse ─────────────────────────────────────────────────────────────────
	var req dto.CreateJobRequest
	if err := h.readJSON(w, r, &req); err != nil {
		return
	}

	// ── Validate ──────────────────────────────────────────────────────────────
	if err := req.Validate(); err != nil {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, err.Error())
		return
	}
	if req.ClientRef != "" || len(req.DependsOnRefs) > 0 {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "batch references require POST /jobs/batch")
		return
	}

	ctxTenant := middleware.TenantIDFromContext(r.Context())
	if middleware.IsClientTenant(ctxTenant) {
		if req.TenantID != "" && req.TenantID != ctxTenant {
			h.writeError(w, http.StatusForbidden, apperr.CodePermissionDenied, "access denied for tenant")
			return
		}
		req.TenantID = ctxTenant
	}

	// ── Delegate to service ───────────────────────────────────────────────────
	var webhookConfig *jobs.WebhookConfig
	if req.Webhook != nil {
		webhookConfig = &jobs.WebhookConfig{
			URL:    req.Webhook.URL,
			Secret: req.Webhook.Secret,
			Events: webhooks.NormalizeEvents(req.Webhook.Events),
		}
		if len(webhookConfig.Events) == 0 {
			webhookConfig.Events = []string{"completed", "failed"}
		}
	}

	job, err := h.service.CreateJobWithDedupMode(r.Context(), req.Type, req.Payload, req.Labels, req.Priority, req.MaxRetries, req.BackoffAlgorithm, req.BackoffJitter, req.CronExpr, req.RunAt, req.CorrelationID, req.Timeout, req.Version, req.TenantID, webhookConfig, req.DedupKey, req.Dependencies, req.ShardKey, req.TTLSeconds, req.DedupMode)
	if err != nil {
		var existing *service.ExistingJobError
		if errors.As(err, &existing) && job != nil {
			h.writeJSON(w, http.StatusOK, dto.FromJob(job))
			return
		}
		if job != nil {
			h.writeJSON(w, http.StatusServiceUnavailable, map[string]string{
				"code": "ENQUEUE_UNCONFIRMED", "error": "job saved but queue delivery was not confirmed; check its status before retrying", "job_id": job.ID,
			})
			return
		}
		h.writeAppError(w, err)
		return
	}

	h.logger.Info("job created",
		"job_id", job.ID,
		"job_type", job.Type,
		"correlation_id", job.CorrelationID,
	)
	h.writeJSON(w, http.StatusCreated, dto.FromJob(job))
}

// CreateJobBatch handles POST /jobs/batch.
//
// @Summary      Create multiple jobs
// @Description  Submits up to 100 jobs in a single request.
// @Tags         jobs
// @Accept       json
// @Produce      json
// @Param        request  body      dto.BatchJobRequest  true  "Batch Job Creation Request"
// @Success      200      {object}  dto.BatchJobResponse
// @Failure      400      {object}  dto.ErrorResponse
// @Failure      500      {object}  dto.ErrorResponse
// @Router       /jobs/batch [post]
func (h *JobHandler) CreateJobBatch(w http.ResponseWriter, r *http.Request) {
	var req dto.BatchJobRequest
	if err := h.readJSON(w, r, &req); err != nil {
		return
	}

	if err := req.Validate(); err != nil {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, err.Error())
		return
	}

	ctxTenant := middleware.TenantIDFromContext(r.Context())
	if middleware.IsClientTenant(ctxTenant) {
		for _, jr := range req.Jobs {
			if jr.TenantID != "" && jr.TenantID != ctxTenant {
				h.writeError(w, http.StatusForbidden, apperr.CodePermissionDenied, "access denied for tenant")
				return
			}
		}
	}

	res := dto.BatchJobResponse{
		Total:     len(req.Jobs),
		Processed: len(req.Jobs),
	}

	var batchReqs []struct {
		Type             string
		Payload          map[string]interface{}
		Labels           map[string]string
		Priority         string
		MaxRetries       int
		BackoffAlgorithm string
		BackoffJitter    string
		CronExpr         string
		RunAt            string
		CorrelationID    string
		Timeout          int
		Version          int
		TenantID         string
		Webhook          *jobs.WebhookConfig
		DedupKey         string
		Dependencies     []string
		ClientRef        string
		DependsOnRefs    []string
		ShardKey         string
		TTLSeconds       int
	}

	for _, jr := range req.Jobs {
		if middleware.IsClientTenant(ctxTenant) {
			jr.TenantID = ctxTenant
		}
		var webhookConfig *jobs.WebhookConfig
		if jr.Webhook != nil {
			webhookConfig = &jobs.WebhookConfig{
				URL:    jr.Webhook.URL,
				Secret: jr.Webhook.Secret,
				Events: webhooks.NormalizeEvents(jr.Webhook.Events),
			}
			if len(webhookConfig.Events) == 0 {
				webhookConfig.Events = []string{"completed", "failed"}
			}
		}

		batchReqs = append(batchReqs, struct {
			Type             string
			Payload          map[string]interface{}
			Labels           map[string]string
			Priority         string
			MaxRetries       int
			BackoffAlgorithm string
			BackoffJitter    string
			CronExpr         string
			RunAt            string
			CorrelationID    string
			Timeout          int
			Version          int
			TenantID         string
			Webhook          *jobs.WebhookConfig
			DedupKey         string
			Dependencies     []string
			ClientRef        string
			DependsOnRefs    []string
			ShardKey         string
			TTLSeconds       int
		}{
			Type: jr.Type, Payload: jr.Payload, Labels: jr.Labels, Priority: jr.Priority, MaxRetries: jr.MaxRetries, BackoffAlgorithm: jr.BackoffAlgorithm, BackoffJitter: jr.BackoffJitter, CronExpr: jr.CronExpr, RunAt: jr.RunAt, CorrelationID: jr.CorrelationID, Timeout: jr.Timeout, Version: jr.Version, TenantID: jr.TenantID, Webhook: webhookConfig, DedupKey: jr.DedupKey, Dependencies: jr.Dependencies, ClientRef: jr.ClientRef, DependsOnRefs: jr.DependsOnRefs, ShardKey: jr.ShardKey, TTLSeconds: jr.TTLSeconds,
		})
	}

	createdJobs, err := h.service.CreateJobBatch(r.Context(), batchReqs)
	var deliveryErr *service.BatchEnqueueError
	if err != nil && !errors.As(err, &deliveryErr) {
		h.writeAppError(w, err)
		return
	}

	for i, j := range createdJobs {
		if deliveryErr != nil {
			if _, failed := deliveryErr.Failed[i]; failed {
				res.Failed = append(res.Failed, dto.BatchJobError{Index: i, JobID: j.ID, Error: "job saved but queue delivery was not confirmed"})
				continue
			}
		}
		res.Successful = append(res.Successful, dto.BatchJobResult{Index: i, Job: ptr(dto.FromJob(j))})
	}

	if deliveryErr != nil {
		h.writeJSON(w, http.StatusMultiStatus, res)
		return
	}
	h.writeJSON(w, http.StatusOK, res)
}

func ptr[T any](v T) *T { return &v }

// ListJobs handles GET /jobs with optional query filters.
//
// @Summary      List/search jobs
// @Description  Returns a paginated, filtered list of jobs. Supports filtering by status, type,
//
//	tenant, label key/value, and creation time range.
//
// @Tags         jobs
// @Produce      json
// @Param        status        query  string  false  "Filter by status (pending, processing, completed, failed)"
// @Param        type          query  string  false  "Filter by job type"
// @Param        label_key     query  string  false  "Filter by label key"
// @Param        label_value   query  string  false  "Filter by label value (requires label_key)"
// @Param        created_after query  string  false  "ISO8601 timestamp"
// @Param        created_before query string  false  "ISO8601 timestamp"
// @Param        limit         query  int     false  "Page size (default 20)"
// @Param        offset        query  int     false  "Page offset (default 0)"
// @Success      200           {array} dto.JobResponse
// @Failure      400           {object} dto.ErrorResponse
// @Router       /jobs [get]
func (h *JobHandler) ListJobs(w http.ResponseWriter, r *http.Request) {
	filter := models.JobFilter{
		TenantID:   r.URL.Query().Get("tenant_id"),
		Status:     r.URL.Query().Get("status"),
		Type:       r.URL.Query().Get("type"),
		LabelKey:   r.URL.Query().Get("label_key"),
		LabelValue: r.URL.Query().Get("label_value"),
	}

	// API-key clients are scoped to their own tenant automatically.
	ctxTenant := middleware.TenantIDFromContext(r.Context())
	if middleware.IsClientTenant(ctxTenant) {
		if filter.TenantID != "" && filter.TenantID != ctxTenant {
			h.writeError(w, http.StatusForbidden, apperr.CodePermissionDenied, "access denied for tenant")
			return
		}
		filter.TenantID = ctxTenant
	}

	if after := r.URL.Query().Get("created_after"); after != "" {
		if t, err := time.Parse(time.RFC3339, after); err == nil {
			filter.CreatedAfter = t
		}
	}
	if before := r.URL.Query().Get("created_before"); before != "" {
		if t, err := time.Parse(time.RFC3339, before); err == nil {
			filter.CreatedBefore = t
		}
	}
	if search := r.URL.Query().Get("search"); search != "" {
		filter.SearchQuery = search
	}

	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page <= 0 {
		page = 1
	}

	filter.Limit, _ = strconv.Atoi(r.URL.Query().Get("limit"))
	if filter.Limit <= 0 {
		filter.Limit = 20
	}
	filter.Offset = (page - 1) * filter.Limit
	if filter.Offset < 0 {
		filter.Offset = 0
	}

	jobs, err := h.service.SearchJobs(r.Context(), filter)
	if err != nil {
		h.writeAppError(w, err)
		return
	}

	res := make([]dto.JobResponse, len(jobs))
	for i, j := range jobs {
		res[i] = dto.FromJob(j)
	}

	// Count total matching for pagination metadata
	totalFilter := filter
	totalFilter.Limit = 0
	totalFilter.Offset = 0
	total, _ := h.service.CountJobs(r.Context(), totalFilter)

	h.writeJSON(w, http.StatusOK, map[string]interface{}{
		"jobs":  res,
		"total": total,
		"page":  page,
		"limit": filter.Limit,
	})
}

// GetJobStatus handles GET /jobs/{id}.
//
// @Summary      Get job status
// @Description  Retrieves the current execution status and metadata of a specific job by ID.
// @Tags         jobs
// @Produce      json
// @Param        id       path      string  true  "Job ID"
// @Success      200      {object}  dto.JobResponse
// @Failure      400      {object}  dto.ErrorResponse
// @Failure      404      {object}  dto.ErrorResponse
// @Failure      500      {object}  dto.ErrorResponse
// @Router       /jobs/{id} [get]
func (h *JobHandler) GetJobStatus(w http.ResponseWriter, r *http.Request) {
	// ── Extract path parameter ─────────────────────────────────────────────
	// Compatible with both net/http 1.22+ path params and manual parsing.
	jobID := r.PathValue("id")
	if jobID == "" {
		// Fallback: parse manually for older Go versions.
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/jobs/"), "/")
		jobID = parts[0]
	}

	if jobID == "" {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "missing job ID in path")
		return
	}

	// ── Delegate to service ───────────────────────────────────────────────────
	job, err := h.service.GetJobStatus(r.Context(), jobID)
	if err != nil {
		h.writeAppError(w, err)
		return
	}

	if !h.checkJobTenantAccess(w, r, job) {
		return
	}

	h.writeJSON(w, http.StatusOK, dto.FromJob(job))
}

// GetStats handles GET /api/v1/stats.
//
// @Summary      Get system stats
// @Description  Returns queue lengths, worker count, and approximate job counts.
// @Tags         stats
// @Produce      json
// @Success      200 {object} map[string]interface{}
// @Router       /api/v1/stats [get]
func (h *JobHandler) GetStats(w http.ResponseWriter, r *http.Request) {
	queueLengths, err := h.service.QueueLengths(r.Context())
	if err != nil {
		h.writeAppError(w, err)
		return
	}
	workers, _ := h.service.GetActiveWorkers(r.Context())

	// Scope stats to client tenant when authenticated via API key.
	scopeTenant := ""
	ctxTenant := middleware.TenantIDFromContext(r.Context())
	if middleware.IsClientTenant(ctxTenant) {
		scopeTenant = ctxTenant
	}

	totalPending := int64(0)
	byQueue := make(map[string]int64)
	for qtype, tenants := range queueLengths {
		var queueTotal int64
		for tenant, count := range tenants {
			if scopeTenant == "" || tenant == scopeTenant {
				queueTotal += count
			}
		}
		if queueTotal > 0 {
			byQueue[qtype] = queueTotal
		}
		totalPending += queueTotal
	}

	statusCounts, err := h.service.JobStatusCounts(r.Context(), scopeTenant)
	if err != nil {
		h.writeAppError(w, err)
		return
	}

	dlqCount, _ := h.service.CountFailedJobs(r.Context(), scopeTenant, "")

	priorityDepths, _ := h.service.PriorityPartitionDepths(r.Context())

	totalJobs := int64(0)
	for _, c := range statusCounts {
		totalJobs += c
	}

	stats := map[string]interface{}{
		"total_pending":      totalPending,
		"total_processing":   statusCounts[string(jobs.StatusProcessing)],
		"total_completed":    statusCounts[string(jobs.StatusCompleted)],
		"total_failed":       statusCounts[string(jobs.StatusFailed)],
		"total_dlq":          dlqCount,
		"total_jobs":         totalJobs,
		"queue_breakdown":    queueLengths,
		"priority_breakdown": priorityDepths,
		"worker_count":       len(workers),
		"workers":            workers,
		"tenant_id":          scopeTenant,
		// Legacy fields kept for backward compatibility
		"approx_completed": statusCounts[string(jobs.StatusCompleted)],
		"approx_failed":    statusCounts[string(jobs.StatusFailed)],
	}
	h.writeJSON(w, http.StatusOK, stats)
}

// GetRateLimits handles GET /api/v1/rate-limits.
//
// @Summary      Get per-tenant rate limit status
// @Description  Returns current fixed-window usage for every tenant that has submitted jobs.
// @Tags         monitoring
// @Produce      json
// @Success      200  {object}  map[string]interface{}
// @Failure      500  {object}  dto.ErrorResponse
// @Router       /api/v1/rate-limits [get]
func (h *JobHandler) GetRateLimits(w http.ResponseWriter, r *http.Request) {
	statuses, err := h.service.RateLimitStatus(r.Context())
	if err != nil {
		h.writeAppError(w, err)
		return
	}

	window := int64(1)
	limit := int64(0)
	for _, s := range statuses {
		if window == 1 {
			window = s.WindowSeconds
		}
		if s.Limit > limit {
			limit = s.Limit
		}
	}

	h.writeJSON(w, http.StatusOK, map[string]interface{}{
		"window_seconds": window,
		"limit":          limit,
		"unlimited":      limit == 0,
		"tenants":        statuses,
	})
}

// GetJobDeps returns the DAG dependency chain for a job.
//
// @Summary      Get job dependency graph
// @Description  Returns upstream dependencies and downstream dependents for a job.
// @Tags         jobs
// @Produce      json
// @Param        id   path      string  true  "Job ID"
// @Success      200  {object}  map[string]interface{}
// @Failure      404  {object}  dto.ErrorResponse
// @Router       /api/v1/jobs/{id}/deps [get]
func (h *JobHandler) GetJobDeps(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("id")
	if jobID == "" {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "missing job ID in path")
		return
	}

	job, err := h.service.GetJobStatus(r.Context(), jobID)
	if err != nil {
		h.writeAppError(w, err)
		return
	}
	if !h.checkJobTenantAccess(w, r, job) {
		return
	}

	deps := make([]dto.JobResponse, 0)
	if len(job.Dependencies) > 0 {
		depJobs, err := h.service.GetJobByIDs(r.Context(), job.Dependencies)
		if err == nil {
			for _, d := range depJobs {
				deps = append(deps, dto.FromJob(d))
			}
		}
	}

	// Also find dependents (jobs that list this job as a dependency)
	dependents := make([]dto.JobResponse, 0)
	allJobs, _ := h.service.SearchJobs(r.Context(), models.JobFilter{Limit: 500})
	for _, j := range allJobs {
		for _, depID := range j.Dependencies {
			if depID == jobID {
				dependents = append(dependents, dto.FromJob(j))
				break
			}
		}
	}

	h.writeJSON(w, http.StatusOK, map[string]interface{}{
		"job":        dto.FromJob(job),
		"depends_on": deps,
		"dependents": dependents,
	})
}

// GetMetrics handles GET /metrics.
//
// @Summary      Get queue metrics
// @Description  Retrieves system-wide execution statistics including totals, active jobs, and failure counts.
// @Tags         metrics
// @Produce      json
// @Success      200      {object}  queue.QueueMetrics
// @Failure      500      {object}  dto.ErrorResponse
// @Router       /metrics [get]
func (h *JobHandler) GetMetrics(w http.ResponseWriter, r *http.Request) {
	// Standard Prometheus metrics format.
	promhttp.Handler().ServeHTTP(w, r)
}

// GetWorkers handles GET /workers.
//
// @Summary      Get active workers
// @Description  Retrieves a list of all currently active worker instances and their last heartbeat timestamp.
// @Tags         metrics
// @Produce      json
// @Success      200      {array}   queue.WorkerInfo
// @Failure      500      {object}  dto.ErrorResponse
// @Router       /workers [get]
func (h *JobHandler) GetWorkers(w http.ResponseWriter, r *http.Request) {
	workers, err := h.service.GetActiveWorkers(r.Context())
	if err != nil {
		h.writeAppError(w, err)
		return
	}

	h.writeJSON(w, http.StatusOK, workers)
}

// ── Webhook CRUD ──────────────────────────────────────────────────────────────

// RegisterWebhook handles POST /api/v1/webhooks.
//
// @Summary      Register a webhook
// @Description  Creates a new webhook that will be called on specified events.
// @Tags         webhooks
// @Accept       json
// @Produce      json
// @Param        body  body      object  true  "Webhook registration payload"
// @Success      201   {object}  object
// @Failure      400   {object}  dto.ErrorResponse
// @Router       /api/v1/webhooks [post]
func (h *JobHandler) RegisterWebhook(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL      string   `json:"url"`
		Secret   string   `json:"secret"`
		Events   []string `json:"events"`
		TenantID string   `json:"tenant_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "invalid JSON: "+err.Error())
		return
	}
	defer r.Body.Close()
	if req.URL == "" {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "url is required")
		return
	}
	tenantID := middleware.TenantIDFromContext(r.Context())
	if middleware.IsClientTenant(tenantID) {
		if req.TenantID != "" && req.TenantID != tenantID {
			h.writeError(w, http.StatusForbidden, apperr.CodePermissionDenied, "access denied for tenant")
			return
		}
		// Client API keys always register webhooks for their own tenant.
	} else if req.TenantID != "" {
		tenantID = req.TenantID
	}
	req.Events = webhooks.NormalizeEvents(req.Events)
	wh, err := h.webhookStore.Create(r.Context(), tenantID, req.URL, req.Secret, req.Events)
	if err != nil {
		h.writeAppError(w, err)
		return
	}
	h.writeJSON(w, http.StatusCreated, wh)
}

// ListWebhooks handles GET /api/v1/webhooks.
//
// @Summary      List webhooks
// @Description  Returns all registered webhooks.
// @Tags         webhooks
// @Produce      json
// @Success      200  {array}   object
// @Router       /api/v1/webhooks [get]
func (h *JobHandler) ListWebhooks(w http.ResponseWriter, r *http.Request) {
	ctxTenant := middleware.TenantIDFromContext(r.Context())
	filterTenant := ctxTenant
	if !middleware.IsClientTenant(ctxTenant) {
		filterTenant = r.URL.Query().Get("tenant_id")
	}
	list, err := h.webhookStore.List(r.Context(), filterTenant)
	if err != nil {
		h.writeAppError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, list)
}

// GetWebhook handles GET /api/v1/webhooks/{id}.
//
// @Summary      Get webhook by ID
// @Description  Returns a single webhook configuration.
// @Tags         webhooks
// @Produce      json
// @Param        id   path      string  true  "Webhook ID"
// @Success      200  {object}  object
// @Failure      404  {object}  dto.ErrorResponse
// @Router       /api/v1/webhooks/{id} [get]
func (h *JobHandler) GetWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	wh, ok := h.loadWebhookForTenant(w, r, id)
	if !ok {
		return
	}
	h.writeJSON(w, http.StatusOK, wh)
}

// GetWebhookDeliveries handles GET /api/v1/webhooks/{id}/deliveries.
//
// @Summary      Get webhook delivery history
// @Description  Returns the last N delivery attempts (status codes, retry attempts, backoff state) for a webhook endpoint.
// @Tags         webhooks
// @Produce      json
// @Param        id     path   string  true  "Webhook ID"
// @Param        limit  query  int     false  "Max deliveries to return (default 20)"
// @Success      200    {array}  webhooks.DeliveryRecord
// @Failure      404    {object}  dto.ErrorResponse
// @Router       /api/v1/webhooks/{id}/deliveries [get]
func (h *JobHandler) GetWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	wh, ok := h.loadWebhookForTenant(w, r, id)
	if !ok {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 20
	}
	records, err := h.webhookStore.ListDeliveries(r.Context(), wh.URL, limit)
	if err != nil {
		h.writeError(w, http.StatusInternalServerError, apperr.CodeInternal, "failed to load delivery history")
		return
	}
	if records == nil {
		records = []webhooks.DeliveryRecord{}
	}
	h.writeJSON(w, http.StatusOK, records)
}

// UpdateWebhook handles PUT /api/v1/webhooks/{id}.
//
// @Summary      Update a webhook
// @Description  Updates an existing webhook's URL, secret or event filters.
// @Tags         webhooks
// @Accept       json
// @Produce      json
// @Param        id    path    string  true  "Webhook ID"
// @Param        body  body    object  true  "Updated webhook fields"
// @Success      200   {object}  object
// @Failure      404   {object}  dto.ErrorResponse
// @Router       /api/v1/webhooks/{id} [put]
func (h *JobHandler) UpdateWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := h.loadWebhookForTenant(w, r, id); !ok {
		return
	}
	var req struct {
		URL    string   `json:"url"`
		Secret string   `json:"secret"`
		Events []string `json:"events"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "invalid JSON: "+err.Error())
		return
	}
	defer r.Body.Close()
	wh, err := h.webhookStore.Update(r.Context(), id, req.URL, req.Secret, req.Events)
	if err != nil {
		h.writeError(w, http.StatusNotFound, apperr.CodeNotFound, "webhook not found")
		return
	}
	h.writeJSON(w, http.StatusOK, wh)
}

// DeleteWebhook handles DELETE /api/v1/webhooks/{id}.
//
// @Summary      Delete a webhook
// @Description  Removes a webhook by ID.
// @Tags         webhooks
// @Param        id   path      string  true  "Webhook ID"
// @Success      204  "No Content"
// @Failure      404  {object}  dto.ErrorResponse
// @Router       /api/v1/webhooks/{id} [delete]
func (h *JobHandler) DeleteWebhook(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := h.loadWebhookForTenant(w, r, id); !ok {
		return
	}
	if err := h.webhookStore.Delete(r.Context(), id); err != nil {
		h.writeAppError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PauseJob handles POST /jobs/{id}/pause.
//
// @Summary      Pause a job
// @Description  Prevents a job from being processed until resumed.
// @Tags         jobs
// @Produce      json
// @Param        id   path      string  true  "Job ID"
// @Success      200  {object}  map[string]string
// @Failure      400  {object}  dto.ErrorResponse
// @Router       /api/v1/jobs/{id}/pause [post]
func (h *JobHandler) PauseJob(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("id")
	if jobID == "" {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "missing job ID in path")
		return
	}
	if _, ok := h.loadJobForTenant(w, r, jobID); !ok {
		return
	}
	if err := h.service.PauseJob(r.Context(), jobID); err != nil {
		h.writeAppError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]string{"status": "paused", "job_id": jobID})
}

// ResumeJob handles POST /jobs/{id}/resume.
//
// @Summary      Resume a job
// @Description  Resumes processing for a previously paused job.
// @Tags         jobs
// @Produce      json
// @Param        id   path      string  true  "Job ID"
// @Success      200  {object}  map[string]string
// @Failure      400  {object}  dto.ErrorResponse
// @Router       /api/v1/jobs/{id}/resume [post]
func (h *JobHandler) ResumeJob(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("id")
	if jobID == "" {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "missing job ID in path")
		return
	}
	if _, ok := h.loadJobForTenant(w, r, jobID); !ok {
		return
	}
	if err := h.service.ResumeJob(r.Context(), jobID); err != nil {
		h.writeAppError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]string{"status": "resumed", "job_id": jobID})
}

// UpdateRecurringSchedule handles PATCH /jobs/{id}/schedule.
// @Summary Update a recurring job schedule
// @Tags jobs
// @Accept json
// @Produce json
// @Param id path string true "Job ID"
// @Param request body object true "New cron expression"
// @Success 200 {object} dto.JobResponse
// @Router /jobs/{id}/schedule [patch]
func (h *JobHandler) UpdateRecurringSchedule(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("id")
	if _, ok := h.loadJobForTenant(w, r, jobID); !ok {
		return
	}
	var req struct {
		CronExpr string `json:"cron_expr"`
	}
	if err := h.readJSON(w, r, &req); err != nil {
		return
	}
	job, err := h.service.UpdateRecurringSchedule(r.Context(), jobID, req.CronExpr)
	if err != nil {
		h.writeAppError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, dto.FromJob(job))
}

// JobEventsSSE handles GET /events — SSE stream of job status changes.
//
// @Summary      Stream job events (SSE)
// @Description  Opens a server-sent event stream for real-time job status changes.
// @Tags         events
// @Produce      text/event-stream
// @Success      200  "SSE stream"
// @Router       /api/v1/events [get]
func (h *JobHandler) JobEventsSSE(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming not supported", http.StatusInternalServerError)
		return
	}

	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := h.sseBroker.Subscribe()
	defer h.sseBroker.Unsubscribe(ch)

	// Send initial keepalive.
	fmt.Fprintf(w, ": keepalive\n\n")
	flusher.Flush()

	// Session-based connections are re-validated periodically so the stream is
	// torn down when the operator session expires or is revoked.
	authType, _ := r.Context().Value(middleware.ContextKeyAuthType).(string)
	sess := middleware.SessionFromContext(r.Context())

	// API-key clients (the client portal) only see events for their own tenant.
	// Operator sessions and the static operator API key see every event.
	var filterTenant string
	if authType == middleware.AuthTypeAPIKey {
		if tenantID, _ := r.Context().Value(middleware.ContextKeyTenantID).(string); tenantID != "" && tenantID != "operator" {
			filterTenant = tenantID
		}
	}

	checkInterval := h.sseCheckInterval
	if checkInterval <= 0 {
		checkInterval = 15 * time.Second
	}
	keepaliveTicker := time.NewTicker(checkInterval)
	defer keepaliveTicker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepaliveTicker.C:
			if authType == middleware.AuthTypeSession && sess != nil && h.sessions != nil {
				if _, ok := h.sessions.Get(sess.ID); !ok {
					fmt.Fprintf(w, "event: session_expired\n\ndata: {\"error\":\"session expired\"}\n\n")
					flusher.Flush()
					return
				}
			}
			fmt.Fprintf(w, ": keepalive\n\n")
			flusher.Flush()
		case msg, ok := <-ch:
			if !ok {
				return
			}
			if filterTenant != "" && !sseEventMatchesTenant(msg, filterTenant) {
				continue
			}
			fmt.Fprint(w, msg)
			flusher.Flush()
		}
	}
}

// sseEventMatchesTenant reports whether a serialized SSE message belongs to the
// given tenant. Unparseable messages are delivered rather than dropped so a
// future broker change cannot silently starve a client.
func sseEventMatchesTenant(msg, tenantID string) bool {
	payload := strings.TrimSpace(strings.TrimPrefix(msg, "data: "))
	var ev sse.Event
	if err := json.Unmarshal([]byte(payload), &ev); err != nil {
		return true
	}
	if ev.Tenant == "" {
		return false
	}
	return ev.Tenant == tenantID
}

// CancelJob handles POST /jobs/{id}/cancel.
//
// @Summary      Cancel a job
// @Description  Cancels a pending or running job.
// @Tags         jobs
// @Produce      json
// @Param        id   path      string  true  "Job ID"
// @Success      200  {object}  map[string]string
// @Failure      400  {object}  dto.ErrorResponse
// @Router       /api/v1/jobs/{id}/cancel [post]
func (h *JobHandler) CancelJob(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("id")
	if jobID == "" {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "missing job ID in path")
		return
	}
	if _, ok := h.loadJobForTenant(w, r, jobID); !ok {
		return
	}
	if err := h.service.CancelJob(r.Context(), jobID); err != nil {
		h.writeAppError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled", "job_id": jobID})
}

// UpdateJobProgress handles PATCH /jobs/{id}/progress.
//
// @Summary      Update job progress
// @Description  Sets the progress percentage for an in-flight job.
// @Tags         jobs
// @Accept       json
// @Produce      json
// @Param        id    path    string  true  "Job ID"
// @Param        body  body    object  true  "Progress payload"
// @Success      200   {object}  map[string]interface{}
// @Failure      400   {object}  dto.ErrorResponse
// @Router       /api/v1/jobs/{id}/progress [patch]
func (h *JobHandler) UpdateJobProgress(w http.ResponseWriter, r *http.Request) {
	jobID := r.PathValue("id")
	if jobID == "" {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "missing job ID in path")
		return
	}

	var req struct {
		Progress float64 `json:"progress"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "invalid JSON body: "+err.Error())
		return
	}
	defer r.Body.Close()

	if _, ok := h.loadJobForTenant(w, r, jobID); !ok {
		return
	}

	if err := h.service.UpdateJobProgress(r.Context(), jobID, req.Progress); err != nil {
		h.writeAppError(w, err)
		return
	}

	h.writeJSON(w, http.StatusOK, map[string]interface{}{"job_id": jobID, "progress": req.Progress})
}

// ── helpers ───────────────────────────────────────────────────────────────────

// writeJSON serialises v and writes it with the given status code.
func (h *JobHandler) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		h.logger.Error("failed to write JSON response", "error", err)
	}
}

// writeError writes a standardised error response.
func (h *JobHandler) writeError(w http.ResponseWriter, status int, code, message string) {
	h.writeJSON(w, status, dto.ErrorResponse{Code: code, Error: message})
}

// writeAppError translates a domain AppError into an HTTP response.
func (h *JobHandler) writeAppError(w http.ResponseWriter, err error) {
	var appErr *apperr.AppError
	if !errors.As(err, &appErr) {
		h.logger.Error("unexpected error type", "error", err)
		h.writeError(w, http.StatusInternalServerError, apperr.CodeInternal, "an unexpected error occurred")
		return
	}

	h.logger.Warn("request failed", "code", appErr.Code, "error", appErr.Message)

	status := http.StatusInternalServerError
	switch appErr.Code {
	case apperr.CodeNotFound:
		status = http.StatusNotFound
	case apperr.CodeInvalidArgument:
		status = http.StatusBadRequest
	case apperr.CodeUnauthorized:
		status = http.StatusUnauthorized
	case apperr.CodeQueueFull, apperr.CodeTooManyRequests:
		status = http.StatusTooManyRequests
	case apperr.CodePermissionDenied:
		status = http.StatusForbidden
	case apperr.CodeConflict:
		status = http.StatusConflict
	case apperr.CodePayloadTooLarge:
		status = http.StatusRequestEntityTooLarge
	case apperr.CodeInternal:
		status = http.StatusInternalServerError
	}

	h.writeError(w, status, appErr.Code, appErr.Message)
}

// ListFailedJobs handles GET /api/v1/dlq.
//
// @Summary      List failed jobs
// @Description  Returns a paginated list of jobs that have permanently failed for the tenant.
// @Tags         dlq
// @Produce      json
// @Param        queue  query     string  false  "Queue type filter"
// @Param        limit  query     int     false  "Page size"
// @Param        page   query     int     false  "Page number"
// @Success      200    {array}   dto.JobResponse
// @Failure      401    {object}  dto.ErrorResponse
// @Router       /api/v1/dlq [get]
func (h *JobHandler) ListFailedJobs(w http.ResponseWriter, r *http.Request) {
	tenantID := middleware.TenantIDFromContext(r.Context())
	if !middleware.IsClientTenant(tenantID) {
		tenantID = ""
	}
	jobType := r.URL.Query().Get("queue")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 20
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page <= 0 {
		page = 1
	}
	offset := (page - 1) * limit

	jobs, err := h.service.ListFailedJobs(r.Context(), tenantID, jobType, limit, offset)
	if err != nil {
		h.writeAppError(w, err)
		return
	}

	total, _ := h.service.CountFailedJobs(r.Context(), tenantID, jobType)

	res := make([]dto.JobResponse, len(jobs))
	for i, j := range jobs {
		res[i] = dto.FromJob(j)
	}

	h.writeJSON(w, http.StatusOK, map[string]interface{}{
		"jobs":  res,
		"total": total,
		"page":  page,
		"limit": limit,
	})
}

// GetFailedJobDetail handles GET /api/v1/dlq/{id}.
//
// @Summary      Get failed job details
// @Description  Returns the full state of a failed job, including its error history.
// @Tags         dlq
// @Produce      json
// @Param        id   path      string  true  "Job ID"
// @Success      200  {object}  dto.JobResponse
// @Failure      404  {object}  dto.ErrorResponse
// @Router       /api/v1/dlq/{id} [get]
func (h *JobHandler) GetFailedJobDetail(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	job, ok := h.loadJobForTenant(w, r, id)
	if !ok {
		return
	}

	h.writeJSON(w, http.StatusOK, dto.FromJob(job))
}

// ReplayFailedJob handles POST /api/v1/dlq/{id}/replay.
//
// @Summary      Re-enqueue a failed job
// @Description  Resets a failed job to 'pending' state and enqueues it for immediate retry.
// @Tags         dlq
// @Produce      json
// @Param        id   path      string  true  "Job ID"
// @Success      200  {object}  dto.JobResponse
// @Failure      404  {object}  dto.ErrorResponse
// @Router       /api/v1/dlq/{id}/replay [post]
func (h *JobHandler) ReplayFailedJob(w http.ResponseWriter, r *http.Request) {
	tenantID := middleware.TenantIDFromContext(r.Context())
	if !middleware.IsClientTenant(tenantID) {
		tenantID = ""
	}
	id := r.PathValue("id")

	job, err := h.service.ReplayJob(r.Context(), id, tenantID)
	if err != nil {
		h.writeAppError(w, err)
		return
	}

	h.publishDLQSSE(id, "replayed")
	h.writeJSON(w, http.StatusOK, dto.FromJob(job))
}

func (h *JobHandler) publishDLQSSE(jobID, status string) {
	if h.sseBroker == nil {
		return
	}
	h.sseBroker.Publish(sse.Event{
		Kind:   "dlq",
		JobID:  jobID,
		Status: status,
		Type:   "dlq",
	})
}

// DeleteFailedJob handles DELETE /api/v1/dlq/{id}.
//
// @Summary      Purge a failed job
// @Description  Permanently deletes a single failed job record from the store.
// @Tags         dlq
// @Param        id   path      string  true  "Job ID"
// @Success      204  "No Content"
// @Failure      404  {object}  dto.ErrorResponse
// @Router       /api/v1/dlq/{id} [delete]
func (h *JobHandler) DeleteFailedJob(w http.ResponseWriter, r *http.Request) {
	tenantID := middleware.TenantIDFromContext(r.Context())
	if !middleware.IsClientTenant(tenantID) {
		tenantID = ""
	}
	id := r.PathValue("id")

	if err := h.service.DeleteDLQJob(r.Context(), id, tenantID); err != nil {
		h.writeAppError(w, err)
		return
	}

	h.publishDLQSSE(id, "purged")
	w.WriteHeader(http.StatusNoContent)
}

// BulkPurgeDLQ handles DELETE /api/v1/dlq.
//
// @Summary      Bulk purge failed jobs
// @Description  Deletes all failed jobs for a tenant/queue that are older than the specified timestamp.
// @Tags         dlq
// @Param        queue       query     string  false  "Queue type filter"
// @Param        older_than  query     string  true   "ISO8601 Timestamp"
// @Success      200         {object}  map[string]int64
// @Router       /api/v1/dlq [delete]
func (h *JobHandler) BulkPurgeDLQ(w http.ResponseWriter, r *http.Request) {
	tenantID, _ := r.Context().Value(middleware.ContextKeyTenantID).(string)
	jobType := r.URL.Query().Get("queue")
	olderThanStr := r.URL.Query().Get("older_than")

	if olderThanStr == "" {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "older_than is required")
		return
	}

	olderThan, err := time.Parse(time.RFC3339, olderThanStr)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "invalid timestamp format")
		return
	}

	count, err := h.service.BulkPurgeDLQ(r.Context(), tenantID, jobType, olderThan)
	if err != nil {
		h.writeAppError(w, err)
		return
	}

	h.publishDLQSSE("", "bulk_purged")
	h.writeJSON(w, http.StatusOK, map[string]int64{"deleted": count})
}

// ── Job Types ─────────────────────────────────────────────────────────────────

// ListExternalWorkerHealth reports probes and recent dispatch outcomes to operators.
func (h *JobHandler) ListExternalWorkerHealth(w http.ResponseWriter, r *http.Request) {
	if h.jobTypeStore == nil {
		h.writeError(w, http.StatusServiceUnavailable, apperr.CodeInternal, "job type registry not configured")
		return
	}
	health, err := h.jobTypeStore.ListExternalHealth(r.Context())
	if err != nil {
		h.writeAppError(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]interface{}{"workers": health})
}

// ListJobTypes handles GET /api/v1/job-types.
func (h *JobHandler) ListJobTypes(w http.ResponseWriter, r *http.Request) {
	if h.jobTypeStore == nil {
		h.writeJSON(w, http.StatusOK, map[string]interface{}{"job_types": jobtypes.BuiltIn})
		return
	}
	types, err := h.jobTypeStore.List(r.Context())
	if err != nil {
		h.writeAppError(w, err)
		return
	}
	for i := range types {
		types[i] = types[i].PublicCopy()
	}
	h.writeJSON(w, http.StatusOK, map[string]interface{}{"job_types": types})
}

// CreateJobType handles POST /api/v1/job-types (admin only).
func (h *JobHandler) CreateJobType(w http.ResponseWriter, r *http.Request) {
	if h.jobTypeStore == nil {
		h.writeError(w, http.StatusServiceUnavailable, apperr.CodeInternal, "job type registry not configured")
		return
	}
	var req struct {
		Name             string `json:"name"`
		Description      string `json:"description"`
		Handler          string `json:"handler"`
		PayloadHint      string `json:"payload_hint"`
		ConcurrencyLimit int    `json:"concurrency_limit"`
		EndpointURL      string `json:"endpoint_url"`
		DispatchToken    string `json:"dispatch_token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "invalid JSON: "+err.Error())
		return
	}
	defer r.Body.Close()
	jt, err := h.jobTypeStore.CreateWithEndpoint(r.Context(), req.Name, req.Description, req.Handler, req.PayloadHint, req.ConcurrencyLimit, req.EndpointURL, req.DispatchToken)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, err.Error())
		return
	}
	h.auditLog(r.Context(), "create_job_type", "job_type", jt.Name, "")
	h.writeJSON(w, http.StatusCreated, jt.PublicCopy())
}

// DeleteJobType handles DELETE /api/v1/job-types/{name} (admin only).
func (h *JobHandler) DeleteJobType(w http.ResponseWriter, r *http.Request) {
	if h.jobTypeStore == nil {
		h.writeError(w, http.StatusServiceUnavailable, apperr.CodeInternal, "job type registry not configured")
		return
	}
	name := r.PathValue("name")
	if err := h.jobTypeStore.Delete(r.Context(), name); err != nil {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// UpdateJobType handles PATCH /api/v1/job-types/{name}
func (h *JobHandler) UpdateJobType(w http.ResponseWriter, r *http.Request) {
	if h.jobTypeStore == nil {
		h.writeError(w, http.StatusServiceUnavailable, apperr.CodeInternal, "job type registry not configured")
		return
	}
	name := r.PathValue("name")
	var req struct {
		ConcurrencyLimit int  `json:"concurrency_limit"`
		Paused           bool `json:"paused"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeError(w, http.StatusBadRequest, apperr.CodeInvalidArgument, "invalid JSON")
		return
	}
	if err := h.jobTypeStore.Update(r.Context(), name, req.ConcurrencyLimit, req.Paused); err != nil {
		h.writeError(w, http.StatusInternalServerError, apperr.CodeInternal, err.Error())
		return
	}
	h.auditLog(r.Context(), "update_job_type", "job_type", name, "")
	h.writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *JobHandler) auditLog(ctx context.Context, action, targetType, targetID, details string) {
	actor := "system"
	if role := middleware.RoleFromContext(ctx); role != "" {
		actor = role // admin or viewer
	}
	if sess := middleware.SessionFromContext(ctx); sess != nil {
		actor = sess.Username
	} else if tid := middleware.TenantIDFromContext(ctx); tid != "" {
		actor = "tenant:" + tid
	}

	log := &models.AuditLog{
		ID:         uuid.New().String(),
		Timestamp:  time.Now().UTC(),
		Actor:      actor,
		Action:     action,
		TargetType: targetType,
		TargetID:   targetID,
		Details:    details,
	}
	h.service.Store().LogAuditAction(context.Background(), log) // background ctx so it doesn't cancel
}
