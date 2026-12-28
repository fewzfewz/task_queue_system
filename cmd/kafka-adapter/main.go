package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"task-queue-system/internal/kafkaadapter"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := kafkaadapter.ConfigFromEnv()
	if err != nil {
		logger.Error("invalid Kafka adapter configuration", "error", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if cfg.Mode == "inbound" {
		err = kafkaadapter.RunInbound(ctx, cfg, logger)
	} else {
		err = kafkaadapter.RunOutbound(ctx, cfg, logger)
	}
	if err != nil {
		logger.Error("Kafka adapter stopped", "error", err)
		os.Exit(1)
	}
}
