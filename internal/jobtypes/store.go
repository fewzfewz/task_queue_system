package jobtypes

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

const storeKey = "task_queue:job_types:registered"

// Built-in job types always available without registration.
var BuiltIn = []JobType{
	{Name: "email", Description: "Simulated email delivery (logs only — configure SMTP for production)", Handler: "email", BuiltIn: true},
	{Name: "image", Description: "Image processing pipeline (resize, transform)", Handler: "image", BuiltIn: true},
	{Name: "http", Description: "HTTP callback — POST/GET/PUT to any URL from job payload", Handler: "http", BuiltIn: true},
}

// JobType describes a supported job type and the worker plugin that executes it.
type JobType struct {
	ID               string    `json:"id,omitempty"`
	Name             string    `json:"name"`
	Description      string    `json:"description"`
	Handler          string    `json:"handler"`
	EndpointURL      string    `json:"endpoint_url,omitempty"`
	DispatchToken    string    `json:"dispatch_token,omitempty"`
	PayloadHint      string    `json:"payload_hint,omitempty"`
	BuiltIn          bool      `json:"built_in,omitempty"`
	External         bool      `json:"external,omitempty"`
	ConcurrencyLimit int       `json:"concurrency_limit,omitempty"`
	Paused           bool      `json:"paused,omitempty"`
	CreatedAt        time.Time `json:"created_at,omitempty"`
}

// Store persists admin-registered custom job types in Redis.
type Store struct {
	redis redis.UniversalClient
}

func NewStore(rdb redis.UniversalClient) *Store {
	return &Store{redis: rdb}
}

func (s *Store) Create(ctx context.Context, name, description, handler, payloadHint string, limit int) (*JobType, error) {
	return s.CreateWithEndpoint(ctx, name, description, handler, payloadHint, limit, "", "")
}

// CreateWithEndpoint registers an HTTP worker endpoint for a custom job type.
func (s *Store) CreateWithEndpoint(ctx context.Context, name, description, handler, payloadHint string, limit int, endpointURL, dispatchToken string) (*JobType, error) {
	if name == "" {
		return nil, fmt.Errorf("job type name is required")
	}
	if handler == "" {
		handler = "http"
	}
	if endpointURL != "" {
		u, err := url.Parse(endpointURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.Fragment != "" {
			return nil, fmt.Errorf("endpoint_url must be an absolute HTTP or HTTPS URL without credentials")
		}
		if handler != "http" || dispatchToken == "" {
			return nil, fmt.Errorf("external endpoints require the http handler and a dispatch_token")
		}
	} else if dispatchToken != "" {
		return nil, fmt.Errorf("dispatch_token requires endpoint_url")
	}
	for _, b := range BuiltIn {
		if b.Name == name {
			return nil, fmt.Errorf("job type %q is built-in and cannot be re-registered", name)
		}
	}
	if existing, _ := s.GetByName(ctx, name); existing != nil {
		if endpointURL != "" && existing.EndpointURL == endpointURL && existing.DispatchToken == dispatchToken {
			return existing, nil
		}
		return nil, fmt.Errorf("job type %q already exists", name)
	}

	jt := &JobType{
		ID:               uuid.New().String(),
		Name:             name,
		Description:      description,
		Handler:          handler,
		EndpointURL:      endpointURL,
		DispatchToken:    dispatchToken,
		PayloadHint:      payloadHint,
		ConcurrencyLimit: limit,
		CreatedAt:        time.Now().UTC(),
	}
	data, err := json.Marshal(jt)
	if err != nil {
		return nil, err
	}
	created, err := s.redis.HSetNX(ctx, storeKey, jt.Name, data).Result()
	if err != nil {
		return nil, err
	}
	if !created {
		return nil, fmt.Errorf("job type %q already exists", name)
	}
	return jt, nil
}

// PublicCopy removes private dispatch settings from API responses.
func (j JobType) PublicCopy() JobType {
	j.External = j.EndpointURL != ""
	j.EndpointURL = ""
	j.DispatchToken = ""
	return j
}

func (s *Store) GetByName(ctx context.Context, name string) (*JobType, error) {
	data, err := s.redis.HGet(ctx, storeKey, name).Bytes()
	if err == nil {
		var jt JobType
		if err := json.Unmarshal(data, &jt); err == nil {
			return &jt, nil
		}
	}
	for _, b := range BuiltIn {
		if b.Name == name {
			// If it's in Redis partially (like just limits), it would be caught above.
			// Wait, if it wasn't registered, we return the default built-in.
			return &b, nil
		}
	}
	return nil, fmt.Errorf("job type not found")
}

func (s *Store) List(ctx context.Context) ([]JobType, error) {
	all, err := s.redis.HGetAll(ctx, storeKey).Result()
	if err != nil {
		return nil, err
	}

	out := make([]JobType, 0, len(BuiltIn)+len(all))

	// Start with builtin
	builtInMap := make(map[string]bool)
	for _, b := range BuiltIn {
		if raw, ok := all[b.Name]; ok {
			var jt JobType
			if err := json.Unmarshal([]byte(raw), &jt); err == nil {
				jt.BuiltIn = true // enforce
				out = append(out, jt)
				builtInMap[b.Name] = true
				continue
			}
		}
		out = append(out, b)
		builtInMap[b.Name] = true
	}

	for name, raw := range all {
		if builtInMap[name] {
			continue
		}
		var jt JobType
		if err := json.Unmarshal([]byte(raw), &jt); err != nil {
			continue
		}
		out = append(out, jt)
	}

	return out, nil
}

func (s *Store) Delete(ctx context.Context, name string) error {
	for _, b := range BuiltIn {
		if b.Name == name {
			return fmt.Errorf("cannot delete built-in job type %q", name)
		}
	}
	if err := s.redis.HDel(ctx, storeKey, name).Err(); err != nil {
		return err
	}
	if err := s.redis.HDel(ctx, healthKey, name).Err(); err != nil {
		return err
	}
	return s.redis.Del(ctx, recentRunsKey(name)).Err()
}

// HandlerFor returns the worker plugin name for a job type, or empty if unknown.
func (s *Store) HandlerFor(ctx context.Context, jobType string) string {
	for _, b := range BuiltIn {
		if b.Name == jobType {
			return b.Handler
		}
	}
	jt, err := s.GetByName(ctx, jobType)
	if err != nil || jt == nil {
		return ""
	}
	return jt.Handler
}

// IsAllowed reports whether jobs of the given type may be submitted.
func (s *Store) IsAllowed(ctx context.Context, jobType string) bool {
	for _, b := range BuiltIn {
		if b.Name == jobType {
			return true
		}
	}
	_, err := s.GetByName(ctx, jobType)
	return err == nil
}

func (s *Store) Update(ctx context.Context, name string, limit int, paused bool) error {
	jt, err := s.GetByName(ctx, name)
	if err != nil {
		return err
	}
	jt.ConcurrencyLimit = limit
	jt.Paused = paused
	data, err := json.Marshal(jt)
	if err != nil {
		return err
	}
	return s.redis.HSet(ctx, storeKey, name, data).Err()
}
