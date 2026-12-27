package executor

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"task-queue-system/internal/jobs"
	"task-queue-system/internal/jobtypes"
	"task-queue-system/internal/worker/plugin"
)

// JobExecutor manages the registration and execution of job plugins.
type JobExecutor struct {
	registry       *plugin.Registry
	circuitBreaker *plugin.CircuitBreaker
	jobTypeStore   *jobtypes.Store
	logger         *slog.Logger
	middlewares    []plugin.Middleware
}

// NewJobExecutor creates a JobExecutor using the system-wide global plugin registry.
func NewJobExecutor(logger *slog.Logger, jobTypeStore ...*jobtypes.Store) *JobExecutor {
	je := &JobExecutor{
		registry:       plugin.GetGlobalRegistry(),
		circuitBreaker: plugin.NewCircuitBreaker(5, 30*time.Second),
		logger:         logger,
		middlewares:    []plugin.Middleware{},
	}
	if len(jobTypeStore) > 0 {
		je.jobTypeStore = jobTypeStore[0]
	}
	return je
}

// NewJobExecutorWithRegistry creates a JobExecutor using a custom plugin registry and circuit breaker.
func NewJobExecutorWithRegistry(reg *plugin.Registry, cb *plugin.CircuitBreaker, logger *slog.Logger) *JobExecutor {
	if cb == nil {
		cb = plugin.NewCircuitBreaker(5, 30*time.Second)
	}
	return &JobExecutor{
		registry:       reg,
		circuitBreaker: cb,
		logger:         logger,
		middlewares:    []plugin.Middleware{},
	}
}

// Use appends a new middleware to the execution pipeline.
func (je *JobExecutor) Use(m plugin.Middleware) {
	je.middlewares = append(je.middlewares, m)
}

// RegisterPlugin adds a new job type capability to the executor.

func (je *JobExecutor) GetPlugin(jobType string) plugin.JobPlugin {
	p, _ := je.registry.Get(jobType)
	return p
}

func (je *JobExecutor) RegisterPlugin(p plugin.JobPlugin) {
	if err := je.registry.Register(p); err != nil {
		je.logger.Warn("plugin registration failed", "job_type", p.Type(), "error", err)
	}
}

// ResetCircuitBreaker resets the circuit breaker for the given job type.
func (je *JobExecutor) ResetCircuitBreaker(jobType string) {
	je.circuitBreaker.Reset(jobType)
}

// CircuitBreakerStatus returns the current state of all monitored plugins.
func (je *JobExecutor) CircuitBreakerStatus() map[string]string {
	return je.circuitBreaker.Status()
}

var ErrCircuitOpen = errors.New("circuit breaker is open")

// Execute performs the work for a given job by fetching the appropriate plugin.
// It fulfills the "registry instead of switch-case" requirement by dynamic lookup.
func (je *JobExecutor) Execute(ctx context.Context, job *jobs.Job) (res interface{}, err error) {
	if job == nil {
		return nil, fmt.Errorf("job_executor: cannot execute a nil job")
	}

	// ── Circuit Breaker Check ──────────────────────────────────────────────
	if !je.circuitBreaker.IsAllowed(job.Type) {
		return nil, fmt.Errorf("%w for plugin %q", ErrCircuitOpen, job.Type)
	}

	je.logger.Debug("executing job", "job_id", job.ID, "job_type", job.Type)

	// Fetch plugin from registry using job.Type (or resolve via job type store).
	p, err := je.registry.Get(job.Type)
	dispatchJob := job
	externalType := ""
	if err != nil && je.jobTypeStore != nil {
		if jt, lookupErr := je.jobTypeStore.GetByName(ctx, job.Type); lookupErr == nil {
			p, err = je.registry.Get(jt.Handler)
			if err == nil && jt.EndpointURL != "" {
				externalType = jt.Name
				copy := *job
				copy.Payload = map[string]interface{}{
					"url":     jt.EndpointURL,
					"method":  "POST",
					"body":    job.Payload,
					"headers": map[string]interface{}{"X-Task-Queue-Dispatch-Token": jt.DispatchToken},
				}
				dispatchJob = &copy
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("job_executor: no plugin for %q: %w", job.Type, err)
	}

	// ── Build Middleware Chain ──────────────────────────────────────────────
	didDispatch := false
	finalHandler := func(ctx context.Context, job *jobs.Job) (interface{}, error) {
		// ── Fault Isolation: Recover from Panics ────────────────────────────────
		var panicErr error
		var result interface{}
		func() {
			defer func() {
				if r := recover(); r != nil {
					panicErr = fmt.Errorf("plugin panicked during execution: %v", r)
					je.circuitBreaker.RecordFailure(job.Type, panicErr)
					je.logger.Error("plugin panicked during execution",
						"job_type", job.Type,
						"panic", r,
						"correlation_id", job.CorrelationID,
					)
				}
			}()
			didDispatch = true
			result, err = p.Execute(ctx, dispatchJob)
		}()
		if panicErr != nil {
			return nil, panicErr
		}
		return result, err
	}

	chain := plugin.BuildChain(je.middlewares, finalHandler)
	res, err = chain(ctx, job)
	if externalType != "" && didDispatch {
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		if recordErr := je.jobTypeStore.RecordDispatch(recordCtx, externalType, err == nil); recordErr != nil {
			je.logger.Warn("failed to record external dispatch", "job_type", externalType, "error", recordErr)
		}
		cancel()
	}

	if err != nil {
		je.circuitBreaker.RecordFailure(job.Type, err)
	} else {
		je.circuitBreaker.RecordSuccess(job.Type)
	}

	return
}
