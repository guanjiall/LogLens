.PHONY: help dev dev-backend dev-frontend build build-frontend build-backend \
	test test-go test-frontend lint seed seed-dry-run docker-up docker-down docker-logs clean

BIN_DIR := bin
LOGLENS_BIN := $(BIN_DIR)/loglens
SEED_BIN := $(BIN_DIR)/loglens-seed

help: ## 显示可用的 make 目标
	@awk 'BEGIN {FS = ":.*##"; printf "Usage:\n  make \033[36m<target>\033[0m\n\nTargets:\n"} /^[a-zA-Z0-9_-]+:.*?##/ { printf "  \033[36m%-16s\033[0m %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

dev: ## 并行启动 Go 后端与 Vite 前端开发服务器
	@trap 'kill 0' INT TERM; \
	(go run ./cmd/loglens) & \
	(cd web && npm run dev) & \
	wait

dev-backend: ## 本地启动 Go 后端服务
	go run ./cmd/loglens

dev-frontend: ## 本地启动 Vite 前端开发服务器
	cd web && npm run dev

build-frontend: ## 将 Vite 前端构建到 web/dist 目录
	cd web && npm ci && npm run build

build-backend: ## 构建内嵌 web/dist 的单文件 Go 二进制以及合成日志灌入工具
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 go build -trimpath -o $(LOGLENS_BIN) ./cmd/loglens
	CGO_ENABLED=0 go build -trimpath -o $(SEED_BIN) ./cmd/seed

build: build-frontend build-backend ## 构建前端资源和单文件 Go 二进制

test-go: ## 启用竞态检测运行 Go 单元测试
	go test -v -race ./...

test-frontend: ## 执行 Vite 前端类型检查与构建
	cd web && npm run typecheck && npm run build

test: test-frontend test-go ## 运行前端与 Go 验证检查

lint: ## 运行 go vet 与前端类型检查
	go vet ./...
	cd web && npm run typecheck

seed: ## 通过 Docker Compose 向 VictoriaLogs 写入合成演示日志
	docker compose --profile seed run --rm seed

seed-dry-run: ## 在本地打印示例合成 JSON-line 日志（不依赖 VictoriaLogs）
	go run ./cmd/seed -dry-run -count 10

docker-up: ## 通过 Docker Compose 启动 VictoriaLogs（仅内网）和 LogLens
	docker compose up -d --build

docker-down: ## 停止 Docker Compose 服务
	docker compose down

docker-logs: ## 持续查看 Docker Compose 日志
	docker compose logs -f

clean: ## 清理构建产物
	rm -rf $(BIN_DIR)
	find web/dist -mindepth 1 ! -name '.gitkeep' -delete 2>/dev/null || true
