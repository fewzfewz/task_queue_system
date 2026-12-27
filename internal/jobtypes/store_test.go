package jobtypes

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestStore_CreateAndList(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()

	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	store := NewStore(rdb)
	ctx := context.Background()

	jt, err := store.Create(ctx, "slack-notify", "Slack webhook", "http", `{"url":"..."}`, 0)
	if err != nil {
		t.Fatal(err)
	}
	if jt.Name != "slack-notify" || jt.Handler != "http" {
		t.Fatalf("unexpected job type: %+v", jt)
	}

	if !store.IsAllowed(ctx, "slack-notify") {
		t.Fatal("custom type should be allowed")
	}
	if store.HandlerFor(ctx, "slack-notify") != "http" {
		t.Fatal("expected http handler")
	}

	list, err := store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < 4 { // 3 built-in + 1 custom
		t.Fatalf("expected at least 4 types, got %d", len(list))
	}

	if err := store.Delete(ctx, "slack-notify"); err != nil {
		t.Fatal(err)
	}
	if store.IsAllowed(ctx, "slack-notify") {
		t.Fatal("deleted type should not be allowed")
	}
}

func TestStore_CannotDeleteBuiltIn(t *testing.T) {
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()
	store := NewStore(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	if err := store.Delete(context.Background(), "email"); err == nil {
		t.Fatal("expected error deleting built-in type")
	}
}

func TestStore_ExternalWorkerRegistration(t *testing.T) {
	mr := miniredis.RunT(t)
	defer mr.Close()
	store := NewStore(redis.NewClient(&redis.Options{Addr: mr.Addr()}))
	ctx := context.Background()
	if _, err := store.CreateWithEndpoint(ctx, "bad", "", "http", "", 0, "file:///etc/passwd", "token"); err == nil {
		t.Fatal("expected non-HTTP endpoint rejection")
	}
	if _, err := store.CreateWithEndpoint(ctx, "bad", "", "http", "", 0, "http://worker:5000/bad", ""); err == nil {
		t.Fatal("expected missing dispatch token rejection")
	}
	jt, err := store.CreateWithEndpoint(ctx, "ml_inference", "", "http", "", 0, "http://worker:5000/ml_inference", "private-token")
	if err != nil {
		t.Fatal(err)
	}
	if jt.PublicCopy().DispatchToken != "" || jt.PublicCopy().EndpointURL != "" || !jt.PublicCopy().External {
		t.Fatal("public job type exposed private dispatch settings")
	}
	loaded, err := store.GetByName(ctx, "ml_inference")
	if err != nil || loaded.EndpointURL != jt.EndpointURL || loaded.DispatchToken != jt.DispatchToken {
		t.Fatalf("external dispatch settings were not stored: %+v, %v", loaded, err)
	}
	if repeated, err := store.CreateWithEndpoint(ctx, "ml_inference", "", "http", "", 0, jt.EndpointURL, jt.DispatchToken); err != nil || repeated.ID != jt.ID {
		t.Fatalf("same worker should register idempotently, got %+v, %v", repeated, err)
	}
}
