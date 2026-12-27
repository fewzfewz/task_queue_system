package executor

import (
	"context"
	"fmt"
	"strings"
	"time"

	"task-queue-system/internal/jobs"
)

const (
	externalProbeInterval = 30 * time.Second
	externalProbeTimeout  = 5 * time.Second
)

// MonitorExternalHealth probes registered external workers from the Go worker
// network, using the same HTTP plugin and outbound allowlist as real jobs.
func (je *JobExecutor) MonitorExternalHealth(ctx context.Context, instanceID string) {
	if je.jobTypeStore == nil {
		return
	}
	probe := func() {
		if err := je.probeExternalWorkers(ctx, instanceID); err != nil && ctx.Err() == nil {
			je.logger.Warn("external health probe failed", "error", err)
		}
	}
	probe()
	ticker := time.NewTicker(externalProbeInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			probe()
		}
	}
}

func (je *JobExecutor) probeExternalWorkers(ctx context.Context, instanceID string) error {
	claimed, err := je.jobTypeStore.ClaimProbeLease(ctx, instanceID, externalProbeInterval-5*time.Second)
	if err != nil || !claimed {
		return err
	}
	types, err := je.jobTypeStore.List(ctx)
	if err != nil {
		return err
	}
	p, pluginErr := je.registry.Get("http")
	for _, jt := range types {
		if jt.EndpointURL == "" {
			continue
		}
		start := time.Now()
		status := "up"
		var probeErr error
		if pluginErr != nil {
			probeErr = pluginErr
		} else {
			probeCtx, cancel := context.WithTimeout(ctx, externalProbeTimeout)
			probeJob := jobs.NewJob("http", map[string]interface{}{
				"url": jt.EndpointURL, "method": "GET",
				"headers": map[string]interface{}{"X-Task-Queue-Dispatch-Token": jt.DispatchToken},
			}, nil, jobs.PriorityLow, 0, time.Time{}, "", int(externalProbeTimeout.Seconds()), 1, "")
			result, err := p.Execute(probeCtx, probeJob)
			cancel()
			probeErr = err
			if err == nil {
				data, ok := result.(map[string]interface{})
				code, codeOK := data["status_code"].(int)
				if !ok || !codeOK || code < 200 || code >= 300 {
					probeErr = fmt.Errorf("health probe returned an unexpected response")
				}
			}
		}
		if probeErr != nil {
			status = "down"
			if strings.Contains(probeErr.Error(), "upstream returned 405") {
				status = "unverified"
			}
		}
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		if err := je.jobTypeStore.RecordProbe(recordCtx, jt.Name, status, time.Since(start), probeErr); err != nil {
			je.logger.Warn("failed to store external health", "job_type", jt.Name, "error", err)
		}
		cancel()
	}
	return nil
}
