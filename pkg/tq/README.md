# Go Client SDK for Task Queue

This package provides a strongly-typed, native Go client for interacting with the Task Queue system. It abstracts away HTTP requests, JSON parsing, and authentication boilerplate.

## Installation

The release module path is `github.com/fewzfewz/task_queue_system/pkg/tq`.
After its first tagged release, install with
`go get github.com/fewzfewz/task_queue_system/pkg/tq@v0.1.0`.

Set `DedupMode: "return_existing"` with `DedupKey` to return the original job
on a repeated single submission. Use `ClientRef` and `DependsOnRefs` for batch
dependency graphs. `UpdateSchedule(ctx, jobID, cronExpr)` changes a recurring
template's next run.

## Usage Example

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/fewzfewz/task_queue_system/pkg/tq"
)

func main() {
	// Initialize the client with the API base URL and an API Key.
	// You can generate API Keys from the Operator Dashboard.
	client := tq.NewClient("http://localhost:8080", "tq_live_...")

	// 1. Submit a one-off job
	job, err := client.Submit(context.Background(), tq.SubmitJobRequest{
		Type: "email",
		Payload: map[string]interface{}{
			"to":      "user@example.com",
			"subject": "Welcome!",
		},
	})
	if err != nil {
		log.Fatalf("Submit failed: %v", err)
	}
	fmt.Println("Job queued with ID:", job.ID)

	// 2. Submit a one-off job with deduplication
	dedupJob, err := client.Submit(context.Background(), tq.SubmitJobRequest{
		Type: "email",
		Payload: map[string]interface{}{"to": "user@example.com"},
		DedupKey: "welcome_email_user_123", // prevents duplicate welcome emails!
	})
	if err != nil {
		log.Fatalf("Submit failed: %v", err)
	}
	fmt.Println("Deduplicated job ID:", dedupJob.ID)

	// 3. Batch Submit (up to 100 jobs per request)
	batch, err := client.SubmitBatch(context.Background(), []tq.SubmitJobRequest{
		{Type: "email", Payload: map[string]interface{}{"to": "user1@example.com"}},
		{Type: "email", Payload: map[string]interface{}{"to": "user2@example.com"}},
	})
	if err != nil {
		log.Fatalf("SubmitBatch failed: %v", err)
	}
	fmt.Printf("Batch: %d successful, %d failed\n", len(batch.Successful), len(batch.Failed))

	// 4. Submit a recurring cron job
	cronJob, err := client.Submit(context.Background(), tq.SubmitJobRequest{
		Type: "email",
		Payload: map[string]interface{}{"to": "reports@example.com"},
		CronExpr: "0 8 * * *", // run daily at 8 AM
	})
	if err != nil {
		log.Fatalf("Submit failed: %v", err)
	}
	fmt.Println("Cron scheduled with ID:", cronJob.ID)

	// 5. Fetch Job Status
	status, err := client.GetJob(context.Background(), job.ID)
	if err != nil {
		log.Fatalf("GetJob failed: %v", err)
	}
	fmt.Printf("Job Status: %s (Progress: %.0f%%)\n", status.Status, status.Progress)
}
```

## Features

- **Jobs API**: Submit, Batch Submit, Retrieve, Search, Pause, Resume, and Cancel jobs.
- **Webhooks API**: Register, List, Delete, and Retrieve Webhooks.
- **Strong Typing**: Full Go structs for all job parameters, filters, and webhook configurations.
- **Automatic Auth**: Client transparently attaches the `X-API-Key` header to all outgoing requests.
