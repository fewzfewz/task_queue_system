package models

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
	"task-queue-system/internal/jobs"
)

const deliveryOutboxKey = "task_queue:delivery_outbox"
const deliveryBackfillCursorKey = "task_queue:delivery_outbox:backfill_cursor"
const deliveryBackfillDoneKey = "task_queue:delivery_outbox:backfill_done"

// Check all dedup keys first, then claim them and save jobs and delivery
// intents in one Redis operation. A rejected batch claims no keys.
var saveRedisBatchScript = redis.NewScript(`
    local count = tonumber(ARGV[1])
    local seen = {}
    for i = 0, count - 1 do
        local offset = 2 + i * 6
        local dedup = ARGV[offset + 5]
        if dedup ~= '' then
            if seen[dedup] or redis.call('EXISTS', dedup) == 1 then
                return 0
            end
            seen[dedup] = true
        end
    end
    for i = 0, count - 1 do
        local offset = 2 + i * 6
        local id = ARGV[offset]
        local payload = ARGV[offset + 1]
        local depth_field = ARGV[offset + 2]
        local pending = ARGV[offset + 3]
        local deliver = ARGV[offset + 4]
        local dedup = ARGV[offset + 5]
        if dedup ~= '' then
            redis.call('SET', dedup, id, 'EX', ARGV[3 + count * 6])
        end
        redis.call('HSET', KEYS[1], id, payload)
        if pending == '1' then
            redis.call('HINCRBY', KEYS[2], depth_field, 1)
        end
        if deliver == '1' then
            redis.call('ZADD', KEYS[3], ARGV[2 + count * 6], id)
        end
    end
    return 1
`)

var (
	_ DeliveryOutbox = (*InMemoryStore)(nil)
	_ DeliveryOutbox = (*RedisStore)(nil)
	_ DeliveryOutbox = (*DualStore)(nil)
)

func (s *InMemoryStore) SaveWithDelivery(ctx context.Context, job *jobs.Job, deliver bool) error {
	if job == nil {
		return fmt.Errorf("store: cannot save nil job")
	}
	return s.SaveBatchWithDelivery(ctx, []*jobs.Job{job}, map[string]bool{job.ID: deliver})
}

func (s *InMemoryStore) SaveBatchWithDelivery(_ context.Context, batch []*jobs.Job, deliveryIDs map[string]bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, job := range batch {
		if job == nil {
			return fmt.Errorf("store: cannot save nil job")
		}
	}
	for _, job := range batch {
		copy := *job
		s.data[job.ID] = &copy
		if deliveryIDs[job.ID] {
			s.delivery[job.ID] = time.Now().UTC()
		}
	}
	return nil
}

func (s *InMemoryStore) ListPendingDeliveries(_ context.Context, before time.Time, limit int) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	type pending struct {
		id string
		at time.Time
	}
	all := make([]pending, 0, len(s.delivery))
	for id, at := range s.delivery {
		if at.Before(before) {
			all = append(all, pending{id: id, at: at})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].at.Equal(all[j].at) {
			return all[i].id < all[j].id
		}
		return all[i].at.Before(all[j].at)
	})
	if limit <= 0 || limit > len(all) {
		limit = len(all)
	}
	ids := make([]string, limit)
	for i := range ids {
		ids[i] = all[i].id
	}
	return ids, nil
}

func (s *InMemoryStore) MarkDeliveryConfirmed(_ context.Context, jobID string) error {
	s.mu.Lock()
	delete(s.delivery, jobID)
	s.mu.Unlock()
	return nil
}

func (s *InMemoryStore) CountPendingDeliveries(_ context.Context) (int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return int64(len(s.delivery)), nil
}

func (s *RedisStore) SaveWithDelivery(ctx context.Context, job *jobs.Job, deliver bool) error {
	if job == nil {
		return fmt.Errorf("redis_store: cannot save nil job")
	}
	return s.SaveBatchWithDelivery(ctx, []*jobs.Job{job}, map[string]bool{job.ID: deliver})
}

func (s *RedisStore) SaveBatchWithDelivery(ctx context.Context, batch []*jobs.Job, deliveryIDs map[string]bool) error {
	if len(batch) == 0 {
		return nil
	}
	encoded := make([][]byte, len(batch))
	for i, job := range batch {
		if job == nil {
			return fmt.Errorf("redis_store: cannot save nil job")
		}
		var err error
		encoded[i], err = json.Marshal(job)
		if err != nil {
			return err
		}
	}
	args := make([]interface{}, 0, len(batch)*6+3)
	args = append(args, len(batch))
	for i, job := range batch {
		pending := "0"
		if job.Status == jobs.StatusPending {
			pending = "1"
		}
		deliver := "0"
		if deliveryIDs[job.ID] {
			deliver = "1"
		}
		dedup := ""
		if job.DedupKey != "" {
			dedup = fmt.Sprintf("dedup:%s:%s", job.TenantID, job.DedupKey)
		}
		args = append(args, job.ID, encoded[i], job.Type+"\x00"+job.TenantID, pending, deliver, dedup)
	}
	args = append(args, time.Now().Unix(), int(dedupKeyTTL/time.Second))
	result, err := saveRedisBatchScript.Run(ctx, s.client, []string{jobStoreKey, queueLengthsKey, deliveryOutboxKey}, args...).Int()
	if err != nil {
		return err
	}
	if result == 0 {
		return fmt.Errorf("duplicate key: dedup_key already exists")
	}
	return nil
}

func (s *RedisStore) ListPendingDeliveries(ctx context.Context, before time.Time, limit int) ([]string, error) {
	if limit <= 0 {
		limit = 100
	}
	return s.client.ZRangeByScore(ctx, deliveryOutboxKey, &redis.ZRangeBy{
		Min: "-inf", Max: strconv.FormatInt(before.Unix(), 10), Count: int64(limit),
	}).Result()
}

func (s *RedisStore) MarkDeliveryConfirmed(ctx context.Context, jobID string) error {
	return s.client.ZRem(ctx, deliveryOutboxKey, jobID).Err()
}

func (s *RedisStore) CountPendingDeliveries(ctx context.Context) (int64, error) {
	return s.client.ZCard(ctx, deliveryOutboxKey).Result()
}

// BackfillLegacyDeliveries incrementally moves pre-outbox pending records into
// the outbox. The cursor is persisted after each batch, so scheduler restarts
// resume the scan. Existing queued jobs are safe to encounter: enqueue uses a
// per-job marker to avoid duplicate waiting entries.
func (s *RedisStore) BackfillLegacyDeliveries(ctx context.Context) error {
	done, err := s.client.Exists(ctx, deliveryBackfillDoneKey).Result()
	if err != nil || done != 0 {
		return err
	}
	cursorText, err := s.client.Get(ctx, deliveryBackfillCursorKey).Result()
	if err != nil && err != redis.Nil {
		return err
	}
	var cursor uint64
	if cursorText != "" {
		cursor, err = strconv.ParseUint(cursorText, 10, 64)
		if err != nil {
			return err
		}
	}
	for batch := 0; batch < 10; batch++ {
		entries, next, err := s.client.HScan(ctx, jobStoreKey, cursor, "*", 1000).Result()
		if err != nil {
			return err
		}
		pipe := s.client.TxPipeline()
		for i := 0; i+1 < len(entries); i += 2 {
			var job jobs.Job
			if err := json.Unmarshal([]byte(entries[i+1]), &job); err != nil {
				continue
			}
			if job.Status == jobs.StatusPending && job.CronExpr == "" && len(job.Dependencies) == 0 {
				pipe.ZAddNX(ctx, deliveryOutboxKey, redis.Z{Score: float64(job.CreatedAt.Unix()), Member: job.ID})
			}
		}
		if next == 0 {
			pipe.Set(ctx, deliveryBackfillDoneKey, "1", 0)
			pipe.Del(ctx, deliveryBackfillCursorKey)
		} else {
			pipe.Set(ctx, deliveryBackfillCursorKey, strconv.FormatUint(next, 10), 0)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return err
		}
		if next == 0 {
			return nil
		}
		cursor = next
	}
	return nil
}

func (s *DualStore) deliveryPrimary() (DeliveryOutbox, error) {
	outbox, ok := s.Primary.(DeliveryOutbox)
	if !ok {
		return nil, fmt.Errorf("dual_store: primary does not support delivery outbox")
	}
	return outbox, nil
}

func (s *DualStore) SaveWithDelivery(ctx context.Context, job *jobs.Job, deliver bool) error {
	outbox, err := s.deliveryPrimary()
	if err != nil {
		return err
	}
	if err := outbox.SaveWithDelivery(ctx, job, deliver); err != nil {
		return err
	}
	if s.Secondary != nil {
		if err := s.Secondary.Save(ctx, job); err != nil {
			s.recordSecondaryError("SaveWithDelivery", err, "job_id", job.ID)
		}
	}
	return nil
}

func (s *DualStore) SaveBatchWithDelivery(ctx context.Context, batch []*jobs.Job, deliveryIDs map[string]bool) error {
	outbox, err := s.deliveryPrimary()
	if err != nil {
		return err
	}
	if err := outbox.SaveBatchWithDelivery(ctx, batch, deliveryIDs); err != nil {
		return err
	}
	if s.Secondary != nil {
		if err := s.Secondary.SaveBatch(ctx, batch); err != nil {
			s.recordSecondaryError("SaveBatchWithDelivery", err, "batch_size", len(batch))
		}
	}
	return nil
}

func (s *DualStore) ListPendingDeliveries(ctx context.Context, before time.Time, limit int) ([]string, error) {
	outbox, err := s.deliveryPrimary()
	if err != nil {
		return nil, err
	}
	return outbox.ListPendingDeliveries(ctx, before, limit)
}

func (s *DualStore) MarkDeliveryConfirmed(ctx context.Context, jobID string) error {
	outbox, err := s.deliveryPrimary()
	if err != nil {
		return err
	}
	return outbox.MarkDeliveryConfirmed(ctx, jobID)
}

func (s *DualStore) CountPendingDeliveries(ctx context.Context) (int64, error) {
	outbox, err := s.deliveryPrimary()
	if err != nil {
		return 0, err
	}
	return outbox.CountPendingDeliveries(ctx)
}
