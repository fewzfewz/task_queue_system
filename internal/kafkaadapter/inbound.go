package kafkaadapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/segmentio/kafka-go"
)

type submitResult int

const (
	submitted submitResult = iota
	permanentFailure
	retryLater
)

func dedupKey(message kafka.Message) string {
	return fmt.Sprintf("kafka:%s:%d:%d", message.Topic, message.Partition, message.Offset)
}

func submitMessage(ctx context.Context, client *http.Client, endpoint, key string, message kafka.Message) (submitResult, string) {
	var job map[string]json.RawMessage
	if len(message.Value) == 0 || len(message.Value) > 2<<20 || json.Unmarshal(message.Value, &job) != nil || job == nil {
		return permanentFailure, "message must be a JSON job object under 2 MiB"
	}
	if len(job["type"]) == 0 || string(job["type"]) == "null" {
		return permanentFailure, "job type is required"
	}
	encodedKey, _ := json.Marshal(dedupKey(message))
	job["dedup_key"] = encodedKey
	delete(job, "tenant_id")
	body, err := json.Marshal(job)
	if err != nil {
		return permanentFailure, "invalid job payload"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/jobs", bytes.NewReader(body))
	if err != nil {
		return retryLater, err.Error()
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-API-Key", key)
	response, err := client.Do(request)
	if err != nil {
		return retryLater, err.Error()
	}
	defer response.Body.Close()
	responseBody, _ := io.ReadAll(io.LimitReader(response.Body, 8192))
	if response.StatusCode == http.StatusCreated {
		return submitted, ""
	}
	if response.StatusCode == http.StatusConflict {
		var conflict struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		if json.Unmarshal(responseBody, &conflict) == nil && conflict.Code == "CONFLICT" && strings.Contains(conflict.Error, "dedup_key") {
			return submitted, "already submitted"
		}
	}
	if response.StatusCode == http.StatusBadRequest || response.StatusCode == http.StatusUnprocessableEntity || response.StatusCode == http.StatusRequestEntityTooLarge {
		return permanentFailure, fmt.Sprintf("job rejected with HTTP %d: %s", response.StatusCode, responseBody)
	}
	return retryLater, fmt.Sprintf("job submission returned HTTP %d", response.StatusCode)
}

func RunInbound(ctx context.Context, c Config, logger *slog.Logger) error {
	parsedURL, err := url.ParseRequestURI(c.APIURL)
	if err != nil {
		return fmt.Errorf("invalid TASK_QUEUE_URL: %w", err)
	}
	if parsedURL.Scheme != "https" && !(parsedURL.Scheme == "http" && (parsedURL.Hostname() == "localhost" || parsedURL.Hostname() == "127.0.0.1")) {
		return fmt.Errorf("TASK_QUEUE_URL must use HTTPS outside localhost")
	}
	reader, err := c.reader()
	if err != nil {
		return err
	}
	defer reader.Close()
	dlq, err := c.writer(c.DLQTopic)
	if err != nil {
		return err
	}
	defer dlq.Close()
	client := &http.Client{Timeout: 20 * time.Second}
	for {
		message, err := reader.FetchMessage(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("fetch Kafka message: %w", err)
		}
		for {
			result, reason := submitMessage(ctx, client, c.APIURL, c.APIKey, message)
			if result == permanentFailure {
				payload, _ := json.Marshal(map[string]any{
					"source_topic": message.Topic, "source_partition": message.Partition,
					"source_offset": message.Offset, "value": message.Value, "reason": reason,
				})
				if err := dlq.WriteMessages(ctx, kafka.Message{Key: []byte(dedupKey(message)), Value: payload}); err != nil {
					logger.Error("failed to quarantine invalid Kafka job", "error", err)
					result = retryLater
				} else {
					logger.Warn("quarantined invalid Kafka job", "source", dedupKey(message), "reason", reason)
				}
			}
			if result != retryLater {
				break
			}
			logger.Warn("Kafka job submission retry", "source", dedupKey(message), "reason", reason)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(2 * time.Second):
			}
		}
		if err := reader.CommitMessages(ctx, message); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("commit Kafka message: %w", err)
		}
	}
}
