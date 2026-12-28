package kafkaadapter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"
)

type recordingProducer struct {
	messages []kafka.Message
	fail     bool
}

func (p *recordingProducer) WriteMessages(_ context.Context, messages ...kafka.Message) error {
	if p.fail {
		return errors.New("broker unavailable")
	}
	p.messages = append(p.messages, messages...)
	return nil
}

func TestPublishBatchKeepsRowsUntilBrokerAcknowledges(t *testing.T) {
	dsn := os.Getenv("POSTGRES_CONN_STR")
	if dsn == "" {
		t.Skip("set POSTGRES_CONN_STR for PostgreSQL integration")
	}
	ctx := context.Background()
	root, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	schema := fmt.Sprintf("kafka_adapter_test_%d", time.Now().UnixNano())
	if _, err := root.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = root.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE") })
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = pool.Exec(ctx, `CREATE TABLE kafka_job_event_outbox (
		id BIGSERIAL PRIMARY KEY, job_id TEXT NOT NULL, tenant_id TEXT NOT NULL,
		job_type TEXT NOT NULL, status TEXT NOT NULL, occurred_at TIMESTAMPTZ NOT NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `INSERT INTO kafka_job_event_outbox(job_id, tenant_id, job_type, status, occurred_at)
		VALUES ('job-a', 'tenant-a', 'email', 'completed', NOW())`)
	if err != nil {
		t.Fatal(err)
	}
	producer := &recordingProducer{fail: true}
	if _, err := publishBatch(ctx, pool, producer); err == nil {
		t.Fatal("broker failure should propagate")
	}
	var pending int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM kafka_job_event_outbox`).Scan(&pending); err != nil || pending != 1 {
		t.Fatalf("row lost after broker failure: count=%d err=%v", pending, err)
	}
	producer.fail = false
	if count, err := publishBatch(ctx, pool, producer); err != nil || count != 1 {
		t.Fatalf("publish count=%d err=%v", count, err)
	}
	if len(producer.messages) != 1 || string(producer.messages[0].Key) != "tenant-a:job-a" {
		t.Fatal("wrong published event")
	}
	if count, err := publishBatch(ctx, pool, producer); err != nil || count != 0 {
		t.Fatalf("republished acknowledged event: count=%d err=%v", count, err)
	}
}
