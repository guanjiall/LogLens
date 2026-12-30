# 本地 POC 运行手册（Local POC Runbook）

本手册指导您在本地开发机或演示环境中快速启动 **LogLens + 内部 VictoriaLogs** 完整栈、灌入 100% 合成演示日志、验证前端控制台核心交互流程，并明确必须坚守的安全与部署红线。

---

## 1. 环境准备（Prerequisites）

### Docker Compose 方式（推荐，一键体验）
- Docker Engine `24+` 与 Docker Compose v2（`docker compose version` 可用）
- 本地 `8080` 端口未被占用（或通过 `.env` 中的 `LOGLENS_PORT` 修改）

### 本地源码开发方式（可选）
- Go `1.24+`
- Node.js `22+` 与 npm `10+`
- GNU Make（用于执行 `make dev` / `make test` / `make build`）

---

## 2. 启动流程（Docker Compose）

```bash
# 1. 复制示例环境变量文件（文件内全部为安全占位值）
cp .env.example .env

# 2. 校验 Docker Compose 配置是否合法
docker compose config

# 3. 构建镜像并在后台启动 VictoriaLogs（仅内网）与 LogLens
make docker-up
# 等价命令：docker compose up -d --build

# 4. 查看容器状态与实时日志
docker compose ps
make docker-logs
```

启动完成后，验证服务健康检查端点：

```bash
# 容器探针健康检查
curl -sS http://localhost:8080/healthz

# 前端顶部状态栏使用的健康检查接口
curl -sS http://localhost:8080/api/health
```

预期返回示例：

```json
{"status":"ok","service":"loglens","version":"0.1.0-dev","env":"development"}
```

停止整个本地栈：

```bash
# 仅停止并移除容器（保留 VictoriaLogs 与 SQLite 数据卷）
make docker-down
```

---

## 3. 合成演示数据灌入与重置（`cmd/seed`）

LogLens 内置确定性合成日志生成器（源码位于 `cmd/seed` 与 `internal/seed`），自动构造跨服务分布式链路、中英文双语日志、结构化异常堆栈以及脱敏后的 `http.request` / `http.response` 快照。

### 3.1 首次灌入演示日志

```bash
# 通过 Docker Compose seed profile 向内部 VictoriaLogs 灌入默认 300 条合成日志
make seed
# 等价命令：docker compose --profile seed run --rm seed
```

### 3.2 自定义灌入数量与时间跨度

```bash
# 示例：灌入 600 条分布在最近 48 小时内的合成日志（固定随机种子 99 便于复现）
SEED_COUNT=600 SEED_HOURS=48 SEED_RANDOM_SEED=99 \
  docker compose --profile seed run --rm seed
```

### 3.3 本地预览合成日志（无需启动 VictoriaLogs）

```bash
# 直接在终端打印 10 条生成的规范 JSON Lines 日志，用于核对 Schema
make seed-dry-run
# 等价命令：go run ./cmd/seed -dry-run -count 10
```

### 3.4 彻底清空并重新灌入数据（Re-seeding）

如需重置本地演示数据（清空历史合成日志与 SQLite 状态）：

```bash
# 1. 停止容器并删除持久化数据卷（victorialogs-data 与 loglens-data）
docker compose down -v

# 2. 重新启动服务
make docker-up

# 3. 重新灌入合成演示日志
make seed
```

---

## 4. 访问 LogLens UI 与核心流程验收

在浏览器打开 `http://localhost:8080`，按以下清单逐项验证认证与核心功能：

1. **登录与登出流程：**
   - 未登录访问 `http://localhost:8080` 时，页面展示标准 Web 登录表单；未认证直接调用 `/api/search` 等接口均返回 `401 Unauthorized`。
   - 使用 `.env` 中配置的 `LOGLENS_ADMIN_USERNAME` 与 `LOGLENS_ADMIN_PASSWORD` 完成登录后进入主控制台。
   - 确认顶部栏展示当前登录用户名、角色徽章（`admin` / `viewer`）与 **退出登录** 按钮；点击退出登录后会话立即失效并返回登录页。
2. **顶部状态栏与 `/api/health` 检查：**
   - 确认顶部栏健康状态指示灯显示正常（对应 `GET /api/health` 返回 `status: "ok"`）。
3. **筛选栏（Filter Bar）：**
   - 切换时间范围（如最近 15 分钟 / 1 小时 / 24 小时），测试 **环境（`prod` / `staging`）**、**服务（`order-service`、`payment-service`、`inventory-service`、`user-service`）**、**日志级别（`INFO` / `WARN` / `ERROR`）**、**控制器/方法** 以及 **中英文关键词** 组合检索。
   - 输入任意一条日志的 `trace_id` 或 `request_id`，确认可精准定位该请求。
4. **指标摘要与交互式时间直方图（Histogram）：**
   - 观察总日志量、错误数、告警数与错误率指标卡是否随筛选条件实时更新。
   - **单击柱状图单个时间桶**，确认自动缩小至该时间桶窗口。
   - **按住鼠标横向框选（拖拽）多个时间桶**，确认时间范围自动缩放并刷新下方日志列表与方法排行。
5. **方法错误排行面板与一键下钻（Method Ranking）：**
   - 观察左侧/上方方法错误排行列表（数据来自 `POST /api/methods/ranking`），切换排序方式（按错误数 / 按错误率）。
   - **点击任意高错误方法**（如 `InventoryController#deductStock` 或 `PaymentCallbackController#handleWebhook`），确认筛选栏自动填入对应服务、控制器、方法与 `ERROR` 级别并下钻检索错误日志。
6. **右侧日志详情抽屉（Log Detail Drawer）四个标签页：**
   - 点击表格中任意一条 `ERROR` 日志打开右侧抽屉，依次切换并检查四个标签页：
     - **`请求/响应`：** 查看结构化 JSON 树形式的 `http.request` 与 `http.response`，确认 `Authorization`、`token`、`phone`、`cardNo` 等敏感字段均已脱敏。
     - **`异常堆栈`：** 查看 `exception.type`、`exception.message`、`code.filepath:code.lineno` 及高亮堆栈帧，验证一键复制功能。
     - **`链路日志`：** 确认按相同 `trace_id` 自动正序拉取跨服务完整调用时间线（`user-service` → `inventory-service` → `payment-service` → `order-service`），并可点击链路中其他条目快速切换查看。
     - **`全部字段`：** 测试字段搜索框与分类筛选（全部 / 规范字段 / 原始附加字段），按 `Esc` 键关闭抽屉。

---

## 5. 安全与公网部署红线（Security & Public Deployment Requirements）

在本地 POC、测试环境及任何公网/生产部署中，必须始终坚守以下不可妥协的安全红线：

1. **必须设置高强度管理员密码（禁止使用示例占位密码）：**
   - 首次部署前务必通过宿主机环境变量或私有 `.env` 配置 `LOGLENS_ADMIN_USERNAME` 与高强度随机 `LOGLENS_ADMIN_PASSWORD`（严禁保留 `.env.example` 中的 `CHANGE_ME_STRONG_PASSWORD`）。
   - 初始管理员仅在 SQLite 中尚无同名账号时幂等创建，绝不覆盖已有账号；所有密码使用 `bcrypt` 哈希存储，会话令牌仅以 SHA-256 摘要落库，且绝不打印到任何日志中。
2. **公网部署必须启用 HTTPS 与安全 Cookie：**
   - 公网访问必须前置 TLS/HTTPS 反向代理（如 Nginx、Caddy 或云负载均衡），并建议设置 `LOGLENS_COOKIE_SECURE=true`（或在受信任反代透传 `X-Forwarded-Proto: https` 时配合 `LOGLENS_COOKIE_SECURE=auto` + `LOGLENS_TRUST_PROXY_HEADERS=true`），确保 `HttpOnly`、`SameSite=Lax`、`Secure` 会话 Cookie 仅经加密信道传输。
   - 写接口已默认开启同源校验（`Origin` / `Referer`）与 CSRF 双重提交令牌校验，CORS 默认严格保持同源。
3. **VictoriaLogs 严格仅限内网访问（Internal-Only）：**
   - `docker-compose.yml` 中 `victorialogs` 仅挂载在 `loglens-internal`（`internal: true`）网络上，**严禁**为其添加 `ports:` 宿主机端口映射，也严禁将其暴露到公网。
   - 浏览器客户端**永远不直接连接** VictoriaLogs；所有查询、直方图与排行请求必须经由 LogLens Go 后端在完成会话认证、RBAC 权限校验与参数化安全 LogsQL 构建后代理执行。
4. **`LOGLENS_TRUST_PROXY_HEADERS` 默认值为 `false` 且绝不绕过登录认证：**
   - `LOGLENS_TRUST_PROXY_HEADERS` 默认关闭；即使在受信任反代后开启，也仅用于识别 `X-Forwarded-Proto` 与 `X-Forwarded-For`，**绝不会绕过应用层登录认证**，也不会信任客户端伪造的 `X-LogLens-User` / `X-LogLens-Role` 请求头。审计日志中的操作者与角色始终严格来自服务端已认证会话。
5. **合成演示数据与真实业务日志的清晰边界：**
   - 本公开仓库、文档、示例配置及 `cmd/seed` 生成的数据必须保持 **100% 合成数据**；**严禁**将真实生产日志、密钥、Token、个人隐私数据（PII）或内部主机名提交到仓库。
   - 接入真实业务日志时，请使用独立部署的私有环境与持久化卷，并确保不运行 `make seed` 向生产日志库写入合成数据。

---

## 6. 常见问题排查

| 现象 | 可能原因 | 处理方式 |
| :--- | :--- | :--- |
| 启动后页面为空、无任何日志 | 尚未执行演示数据灌入，或所选时间范围过短 | 执行 `make seed`，并将 UI 时间范围切换为最近 24 小时 |
| `make seed` 报错连接超时 | VictoriaLogs 尚未完成初始化 | 等待数秒后重试 `make seed`（seeder 内置 `/health` 轮询等待） |
| 历史导入日志查不到 | 导入前未调大 `VICTORIALOGS_RETENTION_PERIOD` | 在 `.env` 中调大保留期（如 `90d`）后重启 `victorialogs` 再重新导入 |
| 本地开发模式 `make dev` 接口 502 | 未启动内网 VictoriaLogs 或 `LOGLENS_VICTORIALOGS_URL` 指向不可达 | 本地联调时请使用 `docker compose up` 或在本地内网指向可达的测试 VictoriaLogs 地址 |
