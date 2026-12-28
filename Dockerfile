FROM golang:1.25-alpine AS builder

WORKDIR /app

# Download dependencies first to cache this layer
COPY go.mod go.sum ./
RUN go mod download

# Copy the rest of the source code
COPY . .

# Build binaries statically
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /api ./cmd/api
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /worker ./cmd/worker
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /scheduler ./cmd/scheduler
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /cli ./cmd/cli
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-w -s" -o /kafka-adapter ./cmd/kafka-adapter

# Final lightweight stage
FROM alpine:latest

WORKDIR /app

# Add tzdata for logging time accurately
RUN apk add --no-cache tzdata ca-certificates

# Copy from builder
COPY --from=builder /api /app/api
COPY --from=builder /worker /app/worker
COPY --from=builder /scheduler /app/scheduler
COPY --from=builder /cli /app/cli
COPY --from=builder /kafka-adapter /app/kafka-adapter
COPY db/migrations /app/db/migrations

# Running as a non-root user for security
RUN adduser -D appuser
USER appuser

# Entrypoint will be overridden by docker-compose to choose either api or worker
