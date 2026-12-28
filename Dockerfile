# SPDX-License-Identifier: Apache-2.0
# Copyright 2026 smolboon / smort-code-review Contributors

FROM golang:1.26-alpine AS builder
WORKDIR /src

RUN apk add --no-cache git ca-certificates

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/smort ./cmd/smort \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/smort-server ./cmd/smort-server \
 && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /out/smort-worker ./cmd/smort-worker

FROM alpine:3.21 AS base
LABEL org.opencontainers.image.source="https://github.com/smolboon/smort-code-review" \
      org.opencontainers.image.description="Smort Code Review — AI code review CLI, webhook control plane, and PR worker" \
      org.opencontainers.image.licenses="Apache-2.0"
RUN apk add --no-cache git ca-certificates tzdata \
 && adduser -D -u 10001 smort
COPY --from=builder /out/smort /usr/local/bin/smort
COPY --from=builder /out/smort-server /usr/local/bin/smort-server
COPY --from=builder /out/smort-worker /usr/local/bin/smort-worker
USER smort
WORKDIR /workspace

FROM base AS server
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/smort-server"]

FROM base AS worker
ENTRYPOINT ["/usr/local/bin/smort-worker"]
