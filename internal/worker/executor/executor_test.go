package executor

import (
	"context"
	"errors"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"log/slog"
	"testing"
	"time"

	"task-queue-system/internal/jobs"
	"task-queue-system/internal/jobtypes"
	"task-queue-system/internal/worker/plugin"
)

var zeroTime time.Time

type mockPlugin struct {
	jobType   string
	executeFn func(ctx context.Context, job *jobs.Job) (interface{}, error)
}

func (m *mockPlugin) Type() string { return m.jobType }

func (m *mockPlugin) Execute(ctx context.Context, job *jobs.Job) (interface{}, error) {
	if m.executeFn != nil {
		return m.executeFn(ctx, job)
	}
	return "done", nil
}

func TestJobExecutor_Execute_Success(t *testing.T) {
	reg := plugin.NewRegistry()
	reg.Register(&mockPlugin{jobType: "test-plugin"})
	je := &JobExecutor{registry: reg, circuitBreaker: plugin.NewCircuitBreaker(5, 30*time.Second), logger: slog.Default()}

	job := jobs.NewJob("test-plugin", nil, nil, jobs.PriorityMedium, 3, zeroTime, "", 60, 1, "tenant-a")
	result, err := je.Execute(context.Background(), job)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if result != "done" {
		t.Fatalf("expected 'done', got %v", result)
	}
}

func TestJobExecutor_ExternalWorkerReceivesOriginalPayload(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()
	store := jobtypes.NewStore(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	if _, err := store.CreateWithEndpoint(context.Background(), "ml_inference", "", "http", "", 0, "http://worker:5000/ml_inference", "private-token"); err != nil {
		t.Fatal(err)
	}
	reg := plugin.NewRegistry()
	var received *jobs.Job
	if err := reg.Register(&mockPlugin{jobType: "http", executeFn: func(_ context.Context, job *jobs.Job) (interface{}, error) {
		received = job
		return "done", nil
	}}); err != nil {
		t.Fatal(err)
	}
	je := &JobExecutor{registry: reg, circuitBreaker: plugin.NewCircuitBreaker(5, 30*time.Second), logger: slog.Default(), jobTypeStore: store}
	original := jobs.NewJob("ml_inference", map[string]interface{}{"text": "hello"}, nil, jobs.PriorityMedium, 3, zeroTime, "", 60, 1, "tenant-a")
	if _, err := je.Execute(context.Background(), original); err != nil {
		t.Fatal(err)
	}
	if received == nil || received.Payload["url"] != "http://worker:5000/ml_inference" || received.Payload["body"].(map[string]interface{})["text"] != "hello" {
		t.Fatalf("external dispatch did not receive expected payload: %+v", received)
	}
	if original.Payload["url"] != nil {
		t.Fatal("external dispatch mutated the stored job payload")
	}
}

func TestJobExecutor_Execute_UnknownType(t *testing.T) {
	je := NewJobExecutor(slog.Default())

	job := jobs.NewJob("nonexistent", nil, nil, jobs.PriorityMedium, 3, zeroTime, "", 60, 1, "tenant-a")
	_, err := je.Execute(context.Background(), job)
	if err == nil {
		t.Fatal("expected error for unknown job type")
	}
}

func TestJobExecutor_Execute_NilJob(t *testing.T) {
	je := NewJobExecutor(slog.Default())

	_, err := je.Execute(context.Background(), nil)
	if err == nil {
		t.Fatal("expected error for nil job")
	}
}

func TestJobExecutor_Execute_PluginError(t *testing.T) {
	reg := plugin.NewRegistry()
	reg.Register(&mockPlugin{
		jobType: "failing",
		executeFn: func(ctx context.Context, job *jobs.Job) (interface{}, error) {
			return nil, errors.New("plugin error")
		},
	})
	je := &JobExecutor{registry: reg, circuitBreaker: plugin.NewCircuitBreaker(5, 30*time.Second), logger: slog.Default()}

	job := jobs.NewJob("failing", nil, nil, jobs.PriorityMedium, 3, zeroTime, "", 60, 1, "tenant-a")
	_, err := je.Execute(context.Background(), job)
	if err == nil {
		t.Fatal("expected error from plugin")
	}
}

func TestJobExecutor_Execute_PanicRecovery(t *testing.T) {
	reg := plugin.NewRegistry()
	reg.Register(&mockPlugin{
		jobType: "panicking",
		executeFn: func(ctx context.Context, job *jobs.Job) (interface{}, error) {
			panic("something went wrong")
		},
	})
	je := &JobExecutor{registry: reg, circuitBreaker: plugin.NewCircuitBreaker(5, 30*time.Second), logger: slog.Default()}

	job := jobs.NewJob("panicking", nil, nil, jobs.PriorityMedium, 3, zeroTime, "", 60, 1, "tenant-a")
	_, err := je.Execute(context.Background(), job)
	if err == nil {
		t.Fatal("expected error from panic recovery")
	}
}
