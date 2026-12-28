package postgres

import (
	"context"
	"fmt"
	"time"

	"task-queue-system/internal/jobs"
	"task-queue-system/internal/storage/models"
)

var _ models.DeliveryOutbox = (*PostgresStore)(nil)

func (s *PostgresStore) SaveWithDelivery(ctx context.Context, job *jobs.Job, deliver bool) error {
	if !deliver {
		return s.Save(ctx, job)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := s.saveWithExec(ctx, tx, job); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO job_delivery_outbox (job_id) VALUES ($1) ON CONFLICT (job_id) DO NOTHING`, job.ID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) SaveBatchWithDelivery(ctx context.Context, batch []*jobs.Job, deliveryIDs map[string]bool) error {
	if len(batch) == 0 {
		return nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := s.saveBatchWithExec(ctx, tx, batch); err != nil {
		return err
	}
	for _, job := range batch {
		if !deliveryIDs[job.ID] {
			continue
		}
		if _, err := tx.Exec(ctx, `INSERT INTO job_delivery_outbox (job_id) VALUES ($1) ON CONFLICT (job_id) DO NOTHING`, job.ID); err != nil {
			return fmt.Errorf("postgres: record delivery intent for job %s: %w", job.ID, err)
		}
	}
	return tx.Commit(ctx)
}

func (s *PostgresStore) ListPendingDeliveries(ctx context.Context, before time.Time, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `
		SELECT job_id FROM job_delivery_outbox
		WHERE created_at < $1
		ORDER BY created_at, job_id
		LIMIT $2`, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := make([]string, 0, limit)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *PostgresStore) MarkDeliveryConfirmed(ctx context.Context, jobID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM job_delivery_outbox WHERE job_id = $1`, jobID)
	return err
}

func (s *PostgresStore) CountPendingDeliveries(ctx context.Context) (int64, error) {
	var count int64
	err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM job_delivery_outbox`).Scan(&count)
	return count, err
}
