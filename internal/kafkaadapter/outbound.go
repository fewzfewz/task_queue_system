package kafkaadapter

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/segmentio/kafka-go"
)

const publisherLockID int64 = 0x746b61666b616576

type eventRecord struct {
	ID         int64
	JobID      string
	TenantID   string
	JobType    string
	Status     string
	OccurredAt time.Time
}

type eventProducer interface {
	WriteMessages(context.Context, ...kafka.Message) error
}

func publishBatch(ctx context.Context, pool *pgxpool.Pool, producer eventProducer) (int, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, publisherLockID).Scan(&locked); err != nil {
		return 0, err
	}
	if !locked {
		return 0, nil
	}
	rows, err := tx.Query(ctx, `
		SELECT id, job_id, tenant_id, job_type, status, occurred_at
		FROM kafka_job_event_outbox
		ORDER BY id LIMIT 100 FOR UPDATE SKIP LOCKED`)
	if err != nil {
		return 0, err
	}
	var events []eventRecord
	for rows.Next() {
		var e eventRecord
		if err := rows.Scan(&e.ID, &e.JobID, &e.TenantID, &e.JobType, &e.Status, &e.OccurredAt); err != nil {
			rows.Close()
			return 0, err
		}
		events = append(events, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}
	if len(events) == 0 {
		return 0, nil
	}
	messages := make([]kafka.Message, 0, len(events))
	ids := make([]int64, 0, len(events))
	for _, e := range events {
		payload, err := json.Marshal(map[string]any{
			"event_id": e.ID, "job_id": e.JobID, "tenant_id": e.TenantID,
			"job_type": e.JobType, "status": e.Status, "occurred_at": e.OccurredAt.UTC(),
		})
		if err != nil {
			return 0, err
		}
		messages = append(messages, kafka.Message{Key: []byte(e.TenantID + ":" + e.JobID), Value: payload})
		ids = append(ids, e.ID)
	}
	if err := producer.WriteMessages(ctx, messages...); err != nil {
		return 0, fmt.Errorf("publish Kafka events: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM kafka_job_event_outbox WHERE id = ANY($1)`, ids); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(events), nil
}

func RunOutbound(ctx context.Context, c Config, logger *slog.Logger) error {
	pool, err := pgxpool.New(ctx, c.PostgresDSN)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("connect to PostgreSQL: %w", err)
	}
	writer, err := c.writer(c.Topic)
	if err != nil {
		return err
	}
	defer writer.Close()
	// Enabling the trigger is persistent. It keeps collecting events during
	// adapter restarts and broker outages. The first startup defines the capture boundary.
	command, err := pool.Exec(ctx, `UPDATE kafka_event_outbox_settings SET enabled = TRUE WHERE singleton = TRUE`)
	if err != nil {
		return fmt.Errorf("enable Kafka event capture (apply migrations first): %w", err)
	}
	if command.RowsAffected() != 1 {
		return fmt.Errorf("Kafka event outbox settings row is missing")
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		count, err := publishBatch(ctx, pool, writer)
		if err != nil {
			logger.Error("Kafka event publication failed", "error", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(2 * time.Second):
			}
			continue
		}
		if count > 0 {
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(500 * time.Millisecond):
		}
	}
}
