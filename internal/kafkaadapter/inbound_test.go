package kafkaadapter

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/segmentio/kafka-go"
)

func TestSubmitMessageDeduplicatesRetries(t *testing.T) {
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/jobs" || r.Header.Get("X-API-Key") != "key" {
			t.Error("wrong request")
		}
		defer r.Body.Close()
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		if len(bodies) == 1 {
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"code":"CONFLICT","error":"job with this dedup_key already exists"}`))
	}))
	defer server.Close()
	message := kafka.Message{Topic: "orders", Partition: 2, Offset: 99, Value: []byte(`{"type":"email","payload":{},"dedup_key":"unsafe","tenant_id":"other-tenant"}`)}
	for range 2 {
		result, _ := submitMessage(context.Background(), server.Client(), server.URL, "key", message)
		if result != submitted {
			t.Fatalf("wanted submitted, got %d", result)
		}
	}
	if len(bodies) != 2 || bodies[0] != bodies[1] || !strings.Contains(bodies[0], `"dedup_key":"kafka:orders:2:99"`) {
		t.Fatalf("dedup key did not remain stable: %v", bodies)
	}
	if strings.Contains(bodies[0], "tenant_id") {
		t.Fatal("message selected a tenant")
	}
}

func TestSubmitMessageClassifiesFailures(t *testing.T) {
	message := kafka.Message{Topic: "orders", Value: []byte(`{"type":"email"}`)}
	for _, tc := range []struct {
		status int
		want   submitResult
	}{
		{http.StatusBadRequest, permanentFailure},
		{http.StatusServiceUnavailable, retryLater},
		{http.StatusUnauthorized, retryLater},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) }))
		got, _ := submitMessage(context.Background(), server.Client(), server.URL, "key", message)
		server.Close()
		if got != tc.want {
			t.Fatalf("HTTP %d classified as %d, want %d", tc.status, got, tc.want)
		}
	}
	message.Value = []byte(`[]`)
	if got, _ := submitMessage(context.Background(), http.DefaultClient, "http://invalid", "key", message); got != permanentFailure {
		t.Fatalf("invalid JSON shape classified as %d", got)
	}
}
