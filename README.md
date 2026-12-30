# LogLens

LogLens is a lightweight, self-hosted log exploration platform built on **VictoriaLogs** and delivered as a **single Go binary with an embedded React/TypeScript/Vite frontend** and SQLite metadata storage.

> **Status:** Phase 1 — Core Log Search, Analytics, Detail Drawer, and Integration/Runbook Documentation (PR 1–6).

## Documentation

以下生产级接入与运维文档位于 `docs/` 目录（简体中文）：

- [本地 POC 运行手册（Local POC Runbook）](docs/local-poc-runbook.md)：Docker Compose 启动、合成数据灌入与重置、UI 核心流程验收及安全部署红线。
- [Spring Boot 结构化日志接入指南](docs/spring-boot-integration.md)：24 个规范 JSON 字段定义、`HandlerInterceptor` 自动注入、链路追踪透传、HTTP 脱敏快照与 Logback 配置。
- [存量服务器日志文件采集指南（Fluent Bit & Vector）](docs/log-file-ingestion.md)：实时采集与历史日志导入、多行堆栈合并、`parse_error` 兜底、日志轮转与 `.gz` 归档处理（含 `-retentionPeriod` 与 `_stream_fields` 强制规范）。
- [ELK 双写平滑迁移指南](docs/elk-dual-write-migration.md)：Elasticsearch + VictoriaLogs 并行双写配置、ECS 字段映射表、四维一致性对账及灰度/只读/下线流程。

## Architecture (Phase 1)

```text
  Browser
     │  HTTP (:8080)
     ▼
┌─────────────────────────────────────────────┐
│  LogLens (Single Go Binary + Embedded UI)   │
│  • Serves React/Vite SPA via embed.FS       │
│  • Exposes /healthz (and future /api/*)     │
│  • SQLite volume (/data/loglens.db)         │
└──────────────────────┬──────────────────────┘
                       │  loglens-internal (Docker internal network only)
                       ▼
┌─────────────────────────────────────────────┐
│  VictoriaLogs (Single Node, Internal-Only)  │
│  • NO host/public port mappings             │
│  • JSONLine ingestion (/insert/jsonline)    │
└─────────────────────────────────────────────┘
```

### Key Design Decisions
- **Single-binary delivery:** The Vite/React frontend (`web/dist`) is compiled and embedded into the Go binary via `go:embed`.
- **Internal-only VictoriaLogs:** VictoriaLogs runs exclusively on the `loglens-internal` (`internal: true`) Docker network with **no host port exposure**. Browsers never connect directly to VictoriaLogs.
- **SQLite metadata store:** Data directory and path (`LOGLENS_SQLITE_PATH`) are pre-configured for upcoming users, roles, saved queries, audit logs, and settings.
- **Low-cardinality VictoriaLogs stream fields:** Ingestion strictly uses:
  ```text
  _stream_fields=deployment.environment.name,service.name,service.instance.id
  ```
  High-cardinality fields (`trace_id`, `span_id`, `request_id`, `user`, `tenant`, `IP`, full URL, order ID) and application fields (`app.controller`, `app.controller_class`, `app.handler_method`, `app.handler_signature`) are **never** used as stream fields—they remain normal indexed fields.

## Quick Start (Docker Compose)

1. Copy the example environment file:
   ```bash
   cp .env.example .env
   ```
2. Build and start VictoriaLogs (internal-only) and LogLens:
   ```bash
   make docker-up
   ```
3. Ingest 100% synthetic demo logs into VictoriaLogs:
   ```bash
   make seed
   ```
4. Open LogLens in your browser:
   - UI: `http://localhost:8080`
   - Health check: `http://localhost:8080/healthz`

5. Stop the stack when finished:
   ```bash
   make docker-down
   ```

## Local Development

Prerequisites: Go `1.24+`, Node.js `22+`, npm `10+`.

```bash
# Install frontend dependencies
cd web && npm install && cd ..

# Run Go backend + Vite dev server concurrently
make dev

# Run frontend typecheck/build and Go unit tests
make test

# Build single Go binary (bin/loglens) and seeder (bin/loglens-seed)
make build

# Preview synthetic demo logs without running VictoriaLogs
make seed-dry-run
```

## Synthetic Demo Seeder

The seeder (`cmd/seed` / `internal/seed`) generates deterministic, 100% synthetic logs and posts them to VictoriaLogs at `/insert/jsonline`:
- Multiple services (`order-service`, `payment-service`, `inventory-service`, `user-service`) across `prod` and `staging`.
- Canonical controller, HTTP, and severity fields (`app.controller`, `app.controller_class`, `app.handler_method`, `app.handler_signature`, `http.route`, `http.request.method`, `http.response.status_code`, `severity_text`, `duration_ms`, `request_id`).
- Bilingual Chinese and English log messages.
- Structured exceptions (`exception.type`, `exception.message`, `exception.stacktrace`, `code.filepath`, `code.lineno`).
- Complete multi-service distributed traces (`trace_id`, `span_id`, `parent_span_id`, `request_id`).
- Complete `http.request` (`path`, `headers`, `body`) and `http.response` (`headers`, `body`) snapshots with sensitive fields (`Authorization`, `X-Api-Token`, `password`, `token`, `phone`, `cardNo`) masked.
- Timestamps distributed across the last 24 hours with `INFO`, `WARN`, and `ERROR` entries.

## Security & Privacy

- **Public repository / Synthetic data only:** This repository contains zero production logs, real credentials, personal data, or internal hostnames. All demo data and `.env.example` values are synthetic placeholders.
- **Network isolation:** Never add a `ports:` mapping to `victorialogs` in `docker-compose.yml`. All client access must go through the LogLens backend.
- **Proxy auth headers (`LOGLENS_TRUST_PROXY_HEADERS`):** Defaults to `false`. When `false`, LogLens ignores client-supplied `X-LogLens-User` and `X-LogLens-Role` headers and always runs search/facets requests as `local-viewer` (`viewer`) so callers cannot spoof `admin` or forge audit actors. Only set `LOGLENS_TRUST_PROXY_HEADERS=true` when LogLens runs behind a trusted reverse proxy that strips untrusted client headers and injects authenticated identity/role headers.
