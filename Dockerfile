# syntax=docker/dockerfile:1

FROM --platform=$BUILDPLATFORM golang:1.22-alpine AS builder

ARG TARGETOS=linux
ARG TARGETARCH=amd64

WORKDIR /src
COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal

# Build multi-arch savehub-server (linux/amd64, linux/arm64) + linux/amd64 Steam Deck agent
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
      go build -trimpath -ldflags="-s -w" -o /out/savehub-server ./cmd/savehub-server && \
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
      go build -trimpath -ldflags="-s -w" -o /out/savehub-agent ./cmd/savehub-agent

FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata && \
    mkdir -p /app/data/vault /app/data/logs /app/agent-bin

COPY --from=builder /out/savehub-server /usr/local/bin/savehub-server
COPY --from=builder /out/savehub-agent /app/agent-bin/savehub-agent

ENV TZ=Asia/Shanghai \
    SAVEHUB_PORT=8765 \
    SAVEHUB_VAULT_DIR=/app/data/vault \
    SAVEHUB_LOG_DIR=/app/data/logs \
    SAVEHUB_BACKUP_DIR=/app/data/backups \
    SAVEHUB_AGENT_BIN_DIR=/app/agent-bin \
    SAVEHUB_LOCAL_SYNC_MODE=disabled \
    SAVEHUB_MDNS_ENABLED=false \
    SAVEHUB_DEVICE_NAME=nas

WORKDIR /app
VOLUME ["/app/data"]
EXPOSE 8765

# TCP port probe works cleanly whether auth_token is enabled or disabled.
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s --retries=3 \
  CMD nc -z 127.0.0.1 "${SAVEHUB_PORT:-8765}" || exit 1

ENTRYPOINT ["/usr/local/bin/savehub-server", "--no-tray", "--config", "/app/data/config.yaml"]
