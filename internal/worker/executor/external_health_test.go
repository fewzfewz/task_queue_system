package executor

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"task-queue-system/internal/jobs"
	"task-queue-system/internal/jobtypes"
	"task-queue-system/internal/worker/plugin"
	"task-queue-system/internal/worker/plugins/standard"
)

func TestExternalHealthProbeAndDispatchOutcomes(t *testing.T) {
	t.Setenv("HTTP_ALLOWED_HOSTS", "127.0.0.1")
	var fail atomic.Bool
	var rejectHealth atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ml_inference" || r.Header.Get("X-Task-Queue-Dispatch-Token") != "private-token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodPost && fail.Load() {
			http.Error(w, "failed", http.StatusInternalServerError)
			return
		}
		if r.Method == http.MethodGet && rejectHealth.Load() {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	mr := miniredis.RunT(t)
	defer mr.Close()
	store := jobtypes.NewStore(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	ctx := context.Background()
	if _, err := store.CreateWithEndpoint(ctx, "ml_inference", "", "http", "", 0, server.URL+"/ml_inference", "private-token"); err != nil {
		t.Fatal(err)
	}
	reg := plugin.NewRegistry()
	if err := reg.Register(standard.NewHTTPPlugin(slog.Default())); err != nil {
		t.Fatal(err)
	}
	je := &JobExecutor{registry: reg, circuitBreaker: plugin.NewCircuitBreaker(5, time.Minute), jobTypeStore: store, logger: slog.Default()}
	if err := je.probeExternalWorkers(ctx, "worker-1"); err != nil {
		t.Fatal(err)
	}
	health, err := store.ListExternalHealth(ctx)
	if err != nil || len(health) != 1 || health[0].Status != "up" || health[0].RecentAttempts != 0 {
		t.Fatalf("initial health = %+v, %v", health, err)
	}
	newJob := func() *jobs.Job {
		return jobs.NewJob("ml_inference", map[string]interface{}{"text": "hello"}, nil, jobs.PriorityMedium, 3, time.Time{}, "", 60, 1, "tenant-a")
	}
	if _, err := je.Execute(ctx, newJob()); err != nil {
		t.Fatal(err)
	}
	fail.Store(true)
	if _, err := je.Execute(ctx, newJob()); err == nil {
		t.Fatal("expected failed dispatch")
	}
	health, err = store.ListExternalHealth(ctx)
	if err != nil || health[0].RecentAttempts != 2 || health[0].RecentFailures != 1 || health[0].FailureRate != 0.5 {
		t.Fatalf("dispatch health = %+v, %v", health, err)
	}
	rejectHealth.Store(true)
	mr.FastForward(26 * time.Second)
	if err := je.probeExternalWorkers(ctx, "worker-1"); err != nil {
		t.Fatal(err)
	}
	health, err = store.ListExternalHealth(ctx)
	if err != nil || health[0].Status != "unverified" {
		t.Fatalf("health without GET support = %+v, %v", health, err)
	}
	server.Close()
	mr.FastForward(26 * time.Second)
	if err := je.probeExternalWorkers(ctx, "worker-1"); err != nil {
		t.Fatal(err)
	}
	health, err = store.ListExternalHealth(ctx)
	if err != nil || health[0].Status != "down" {
		t.Fatalf("health after outage = %+v, %v", health, err)
	}
}
