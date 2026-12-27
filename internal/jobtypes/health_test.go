package jobtypes

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestExternalHealthStorageAndDeletion(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()
	store := NewStore(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	ctx := context.Background()
	if _, err := store.CreateWithEndpoint(ctx, "worker-task", "", "http", "", 0, "http://worker:5000/worker-task", "token"); err != nil {
		t.Fatal(err)
	}
	claimed, err := store.ClaimProbeLease(ctx, "worker-1", 25*time.Second)
	if err != nil || !claimed {
		t.Fatalf("first probe lease = %t, %v", claimed, err)
	}
	claimed, err = store.ClaimProbeLease(ctx, "worker-2", 25*time.Second)
	if err != nil || claimed {
		t.Fatalf("duplicate probe lease = %t, %v", claimed, err)
	}
	if err := store.RecordProbe(ctx, "worker-task", "down", 20*time.Millisecond, errors.New("Get http://worker:5000/worker-task with token: connection refused")); err != nil {
		t.Fatal(err)
	}
	for _, success := range []bool{true, false, false} {
		if err := store.RecordDispatch(ctx, "worker-task", success); err != nil {
			t.Fatal(err)
		}
	}
	health, err := store.ListExternalHealth(ctx)
	if err != nil || len(health) != 1 {
		t.Fatalf("health = %+v, %v", health, err)
	}
	got := health[0]
	if got.Status != "down" || got.LastError != "Get [endpoint] with [redacted]: connection refused" || got.RecentAttempts != 3 || got.RecentFailures != 2 || got.FailureRate != 2.0/3.0 {
		t.Fatalf("unexpected health summary: %+v", got)
	}
	if err := store.Delete(ctx, "worker-task"); err != nil {
		t.Fatal(err)
	}
	health, err = store.ListExternalHealth(ctx)
	if err != nil || len(health) != 0 {
		t.Fatalf("health after delete = %+v, %v", health, err)
	}
}
