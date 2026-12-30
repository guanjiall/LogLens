# Stage 1: Build React + TypeScript + Vite frontend
FROM node:22-alpine AS frontend-builder

WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Stage 2: Build single Go binary (with embedded frontend) and synthetic seeder binary
FROM golang:1.24-alpine AS backend-builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ ./cmd/
COPY internal/ ./internal/
COPY web/embed.go ./web/embed.go
COPY --from=frontend-builder /src/web/dist ./web/dist

ARG VERSION=0.1.0-dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X github.com/guanjiall/LogLens/internal/server.Version=${VERSION}" \
    -o /out/loglens ./cmd/loglens && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w" \
    -o /out/loglens-seed ./cmd/seed

# Stage 3: Minimal runtime image
FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata && \
    addgroup -S loglens && \
    adduser -S -G loglens -h /data loglens && \
    mkdir -p /data && \
    chown -R loglens:loglens /data

COPY --from=backend-builder /out/loglens /usr/local/bin/loglens
COPY --from=backend-builder /out/loglens-seed /usr/local/bin/loglens-seed

USER loglens
WORKDIR /data

ENV LOGLENS_ADDR=:8080 \
    LOGLENS_VICTORIALOGS_URL=http://victorialogs:9428 \
    LOGLENS_SQLITE_PATH=/data/loglens.db \
    LOGLENS_LOG_LEVEL=info \
    LOGLENS_ENV=production

EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/loglens"]
