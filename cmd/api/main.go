// @title           Task Queue API
// @version         1.0
// @description     A distributed task queue API for enqueuing and monitoring jobs.
// @host            localhost:8080
// @BasePath        /
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus/promhttp"

	_ "task-queue-system/docs"

	"task-queue-system/internal/api/routes"
	"task-queue-system/internal/api/session"
	"task-queue-system/internal/config"
	"task-queue-system/internal/health"
	"task-queue-system/internal/jobtypes"
	"task-queue-system/internal/logger"
	redisqueue "task-queue-system/internal/queue/redis"
	"task-queue-system/internal/redisutil"
	"task-queue-system/internal/storage"
	"task-queue-system/internal/tracing"
	"task-queue-system/internal/webhooks"
)

func main() {
	if err := run(); err != nil {
		logger.Setup().Error("fatal error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	// ── 1. Setup structured logging ───────────────────────────────────────────
	log := logger.Setup()

	// ── 2. Load configuration ─────────────────────────────────────────────────
	cfg := config.Load()
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("invalid configuration: %w", err)
	}
	if cfg.AdminPassword == "" {
		return fmt.Errorf("invalid configuration: ADMIN_PASSWORD is required")
	}
	log.Info("starting api service", "port", cfg.ServerPort)

	// ── 2b. Initialize OpenTelemetry ───────────────────────────────────────────
	otelShutdown, err := tracing.Init(context.Background(), cfg.OTELExporterOTLPEndpoint)
	if err != nil {
		return fmt.Errorf("failed to init tracing: %w", err)
	}
	if cfg.OTELExporterOTLPEndpoint != "" {
		log.Info("opentelemetry tracing enabled", "endpoint", cfg.OTELExporterOTLPEndpoint)
	}
	defer func() {
		_ = otelShutdown(context.Background())
	}()

	// ── 3. Connect to Redis ───────────────────────────────────────────────────
	redisClient := redisutil.NewClient(cfg)

	// PING Redis to ensure the connection is alive
	pingCtx, pingCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := redisClient.Ping(pingCtx).Err(); err != nil {
		pingCancel()
		return fmt.Errorf("failed to connect to redis: %w", err)
	}
	pingCancel()
	log.Info("connected to redis", "host", cfg.RedisHost)

	// ── 4. Initialise Queue and Store ─────────────────────────────────────────
	q := redisqueue.NewWithRateLimit(redisClient, "jobs", cfg.TenantRateLimit)

	// Initialise store based on configuration (Redis, Postgres, or Dual)
	storeCtx, storeCancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer storeCancel()
	store, err := storage.InitStore(storeCtx, cfg, redisClient)
	if err != nil {
		return fmt.Errorf("failed to initialise storage: %w", err)
	}

	// ── 5. Setup HTTP Server & Routes ─────────────────────────────────────────
	sessionStore := session.NewRedisStore(redisClient, time.Duration(cfg.SessionTTLSeconds)*time.Second)
	router := routes.NewRouter(q, store, log, cfg, webhooks.NewWebhookStore(redisClient), jobtypes.NewStore(redisClient), sessionStore)
	checker := health.NewChecker("api", health.AdaptRedis(redisClient))
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", checker.Live)
	mux.HandleFunc("/readyz", checker.Ready)
	mux.Handle("/", router)
	metricsMux := http.NewServeMux()
	metricsMux.Handle("GET /metrics", promhttp.Handler())
	metricsSrv := &http.Server{
		Addr: fmt.Sprintf(":%s", cfg.MetricsPort), Handler: metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	srv := &http.Server{
		Addr:    fmt.Sprintf(":%s", cfg.ServerPort),
		Handler: mux,
		// Sane timeouts for a production server with streaming/SSE endpoints.
		// A blanket WriteTimeout would prematurely abort long-lived SSE connections.
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	// ── 6. Start Server with Graceful Shutdown ────────────────────────────────
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("http server failed", "error", err)
			os.Exit(1)
		}
	}()
	go func() {
		if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("metrics server failed", "error", err)
			os.Exit(1)
		}
	}()

	// Wait for interrupt signal to gracefully shutdown the server
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Info("shutting down HTTP server...")

	// The context is used to inform the server it has 10 seconds to finish
	// the request it is currently handling
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("HTTP server forced to shutdown", "error", err)
	}
	if err := metricsSrv.Shutdown(shutdownCtx); err != nil {
		log.Error("metrics server forced to shutdown", "error", err)
	}

	// Also cleanly close the redis connection
	_ = redisClient.Close()

	log.Info("API service stopped")
	return nil
}
