package tq

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClientJobContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-API-Key"); got != "tenant-key" {
			t.Errorf("API key = %q", got)
		}
		switch r.URL.Path {
		case "/jobs":
			var body map[string]interface{}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode request: %v", err)
			}
			if body["timeout"] != float64(30) {
				t.Errorf("timeout field = %v", body["timeout"])
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"job-1","type":"custom","status":"pending"}`))
		case "/jobs/job-1":
			_, _ = w.Write([]byte(`{"id":"job-1","type":"custom","status":"completed","result":{"output":"done"},"processed_by":"worker-1"}`))
		case "/jobs/batch":
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = w.Write([]byte(`{"total":2,"processed":2,"successful":[{"index":0,"job":{"id":"job-2","status":"pending"}}],"failed":[{"index":1,"job_id":"job-3","error":"queue delivery unconfirmed"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := NewClient(server.URL, "tenant-key")
	job, err := client.Submit(context.Background(), SubmitJobRequest{Type: "custom", Payload: map[string]interface{}{}, Timeout: 30})
	if err != nil || job.ID != "job-1" {
		t.Fatalf("Submit = %+v, %v", job, err)
	}
	status, err := client.GetJob(context.Background(), job.ID)
	if err != nil || status.Result == nil || status.ProcessedBy != "worker-1" {
		t.Fatalf("GetJob = %+v, %v", status, err)
	}
	batch, err := client.SubmitBatch(context.Background(), []SubmitJobRequest{{Type: "custom", Payload: map[string]interface{}{}}, {Type: "custom", Payload: map[string]interface{}{}}})
	if err != nil || batch.Total != 2 || len(batch.Successful) != 1 || len(batch.Failed) != 1 || batch.Failed[0].JobID != "job-3" {
		t.Fatalf("SubmitBatch = %+v, %v", batch, err)
	}
}
