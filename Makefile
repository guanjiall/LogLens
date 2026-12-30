.PHONY: help dev dev-backend dev-frontend build build-frontend build-backend \
	test test-go test-frontend lint seed seed-dry-run docker-up docker-down docker-logs clean

BIN_DIR := bin
LOGLENS_BIN := $(BIN_DIR)/loglens
SEED_BIN := $(BIN_DIR)/loglens-seed

help: ## Show available make targets
	@awk 'BEGIN {FS = ":.*##"; printf "Usage:\n  make \033[36m<target>\033[0m\n\nTargets:\n"} /^[a-zA-Z0-9_-]+:.*?##/ { printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

dev: ## Run Go backend and Vite dev server concurrently
	@trap 'kill 0' INT TERM; \
	(go run ./cmd/loglens) & \
	(cd web && npm run dev) & \
	wait

dev-backend: ## Run Go backend locally
	go run ./cmd/loglens

dev-frontend: ## Run Vite frontend dev server locally
	cd web && npm run dev

build-frontend: ## Build Vite frontend into web/dist
	cd web && npm ci && npm run build

build-backend: ## Build single Go binary (with embedded web/dist) and seeder binary
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -trimpath -o $(LOGLENS_BIN) ./cmd/loglens
	CGO_ENABLED=0 go build -trimpath -o $(SEED_BIN) ./cmd/seed

build: build-frontend build-backend ## Build frontend and single Go binary

test-go: ## Run Go unit tests with race detector
	go test -v -race ./...

test-frontend: ## Typecheck and build Vite frontend
	cd web && npm run typecheck && npm run build

test: test-frontend test-go ## Run frontend and Go verification checks

lint: ## Run go vet and frontend typecheck
	go vet ./...
	cd web && npm run typecheck

seed: ## Ingest synthetic demo logs into VictoriaLogs via Docker Compose
	docker compose --profile seed run --rm seed

seed-dry-run: ## Print sample synthetic JSON-line logs locally without VictoriaLogs
	go run ./cmd/seed -dry-run -count 10

docker-up: ## Start VictoriaLogs (internal-only) and LogLens via Docker Compose
	docker compose up -d --build

docker-down: ## Stop Docker Compose services
	docker compose down

docker-logs: ## Tail Docker Compose logs
	docker compose logs -f

clean: ## Remove build artifacts
	rm -rf $(BIN_DIR)
	find web/dist -mindepth 1 ! -name '.gitkeep' -delete 2>/dev/null || true
