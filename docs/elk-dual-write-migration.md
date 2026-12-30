# ELK 双写平滑迁移指南

本文档面向已部署 **Elasticsearch + Logstash/Filebeat + Kibana（ELK）** 的团队，提供一套**零业务中断、可量化对账、可随时回滚**的平滑迁移方案：在保持现有 Elasticsearch 写入、Kibana 看板与告警规则完全不变的前提下，在采集层增加一条并行输出至内部 VictoriaLogs，经过多维度一致性验证与灰度放量后，再分阶段将 ELK 切换为只读并安全下线。

---

## 1. 双写迁移架构

```text
Spring Boot / 业务服务日志文件或 stdout
                │
                ▼
    采集与路由层（Fluent Bit / Vector / Logstash）
          ┌─────┴─────────────────────────────┐
          │ 现有链路（保持 100% 不变）          │ 新增并行链路（双写至 VictoriaLogs）
          ▼                                   ▼
┌─────────────────────┐             ┌──────────────────────────────────────────────┐
│ Elasticsearch 集群   │             │ VictoriaLogs（仅内网，严禁公网暴露）          │
│ • 现有 Kibana 看板   │             │ • /insert/jsonline                           │
│ • 现有告警规则       │             │ • _stream_fields=deployment.environment.name,│
└─────────────────────┘             │                  service.name,               │
                                    │                  service.instance.id         │
                                    └───────────────────────┬──────────────────────┘
                                                            ▼
                                               ┌─────────────────────────┐
                                               │ LogLens 控制台与 API     │
                                               │ • 检索 / 直方图 / 排行   │
                                               └─────────────────────────┘
```

### 双写核心原则
1. **故障隔离：** VictoriaLogs 输出链路必须配置独立队列或重试上限，确保新链路短暂不可用时**绝不阻塞**原有 Elasticsearch 写入。
2. **字段无损映射：** 在发送至 VictoriaLogs 前，将 ELK / ECS 字段转换为 LogLens 规范 Schema，同时保留原有发往 ES 的字段结构不变。
3. **严格流字段约束：** 发往 VictoriaLogs 的 `_stream_fields` 必须且只能是 `deployment.environment.name,service.name,service.instance.id`。

---

## 2. 双写管道配置示例

### 2.1 Fluent Bit 双写配置（Elasticsearch + VictoriaLogs）

```ini
# 假设上游 [INPUT] 与 [FILTER] 已产出 tag 为 app.logs 的日志记录

# 输出 1：保留现有 Elasticsearch 输出（配置完全不变）
[OUTPUT]
    Name               es
    Match              app.logs
    Host               es-ingest.example.internal
    Port               9200
    Logstash_Format    On
    Logstash_Prefix    demo-app-logs
    Suppress_Type_Name On
    Retry_Limit        5

# 输出 2：新增并行输出到内部 VictoriaLogs（严格限定 3 个低基数 _stream_fields）
[OUTPUT]
    Name               http
    Match              app.logs
    Host               victorialogs.example.internal
    Port               9428
    URI                /insert/jsonline?_stream_fields=deployment.environment.name,service.name,service.instance.id&_time_field=_time&_msg_field=_msg
    Format             json_lines
    Json_date_key      false
    Compress           gzip
    # 限制重试次数，避免新链路异常反压影响主链路
    Retry_Limit        3
```

### 2.2 Vector 双写配置（Elasticsearch + VictoriaLogs）

Vector 天然支持将同一份上游数据分叉为两条独立转换与输出路径，相互之间通过独立 buffer 完全隔离：

```toml
# 路径 A：原有 Elasticsearch 输出（直接消费上游 parsed_logs，不改变任何既有字段）
[sinks.elasticsearch_legacy]
type = "elasticsearch"
inputs = ["parsed_logs"]
endpoints = ["http://es-ingest.example.internal:9200"]
bulk.index = "demo-app-logs-%Y.%m.%d"
buffer.type = "disk"
buffer.max_size = 536870912

# 路径 B1：将 ELK / ECS 字段转换为 LogLens 规范 Schema（仅作用于 VictoriaLogs 分支）
[transforms.to_loglens_schema]
type = "remap"
inputs = ["parsed_logs"]
source = '''
# 时间、消息与日志级别映射
._time = del(."@timestamp") ?? ._time ?? format_timestamp!(now(), "%Y-%m-%dT%H:%M:%S%.3fZ")
._msg = del(.message) ?? ._msg ?? ""
.severity_text = upcase(string(del(."log.level") ?? del(.level) ?? .severity_text ?? "INFO"))

# 三个核心低基数流字段映射
."deployment.environment.name" = del(."service.environment") ?? del(.env) ?? ."deployment.environment.name" ?? "prod"
."service.name" = del(."service.name") ?? del(.app) ?? "order-service"
."service.instance.id" = del(."host.name") ?? del(."kubernetes.pod.name") ?? ."service.instance.id" ?? "order-service-pod-a1"

# 链路追踪与请求 ID 映射
if exists(."trace.id") { .trace_id = del(."trace.id") }
if exists(."span.id") { .span_id = del(."span.id") }
if exists(."http.request.id") { .request_id = del(."http.request.id") }

# 异常与代码位置映射
if exists(."error.type") { ."exception.type" = del(."error.type") }
if exists(."error.message") { ."exception.message" = del(."error.message") }
if exists(."error.stack_trace") { ."exception.stacktrace" = del(."error.stack_trace") }

# 线程与 Logger 映射
if exists(."process.thread.name") { ."thread.name" = del(."process.thread.name") }
'''

# 路径 B2：并行写入内部 VictoriaLogs（独立磁盘缓冲，故障不阻塞 ES）
[sinks.victorialogs_new]
type = "http"
inputs = ["to_loglens_schema"]
uri = "http://victorialogs.example.internal:9428/insert/jsonline?_stream_fields=deployment.environment.name,service.name,service.instance.id&_time_field=_time&_msg_field=_msg"
method = "post"
compression = "gzip"
encoding.codec = "json"
framing.method = "newline_delimited"
request.headers.Content-Type = "application/stream+json"
buffer.type = "disk"
buffer.max_size = 536870912
buffer.when_full = "drop_newest"
```

### 2.3 Logstash 双写配置（Elasticsearch + VictoriaLogs）

```ruby
# Logstash pipeline 示例：在 filter 中补齐 LogLens 字段，并在 output 中并行写入 ES 与 VictoriaLogs
filter {
  # 保留原始字段供 Elasticsearch 使用，同时补齐 VictoriaLogs 规范字段
  mutate {
    add_field => {
      "_time" => "%{@timestamp}"
      "_msg"  => "%{message}"
    }
  }

  # 若尚未存在三个规范流字段，从 ECS / 传统字段兜底复制
  if ![deployment.environment.name] {
    mutate { add_field => { "deployment.environment.name" => "%{[service][environment]}" } }
  }
  if ![service.name] {
    mutate { add_field => { "service.name" => "%{[service][name]}" } }
  }
  if ![service.instance.id] {
    mutate { add_field => { "service.instance.id" => "%{[host][name]}" } }
  }
}

output {
  # 输出 1：现有 Elasticsearch 输出保持不变
  elasticsearch {
    hosts => ["http://es-ingest.example.internal:9200"]
    index => "demo-app-logs-%{+YYYY.MM.dd}"
  }

  # 输出 2：新增 VictoriaLogs HTTP 输出（仅限内网访问）
  http {
    url => "http://victorialogs.example.internal:9428/insert/jsonline?_stream_fields=deployment.environment.name,service.name,service.instance.id&_time_field=_time&_msg_field=_msg"
    http_method => "post"
    format => "json_batch"
    content_type => "application/stream+json"
    # 开启连接超时保护，防止影响主管道
    connect_timeout => 5
    socket_timeout => 10
  }
}
```

---

## 3. 字段映射总表（ELK / ECS / Logstash → LogLens 规范 Schema）

| ELK / ECS / Logstash 常见字段 | LogLens 规范字段 | 转换说明 |
| :--- | :--- | :--- |
| `@timestamp` | `_time` | 统一为 UTC RFC3339 格式（如 `2026-05-01T08:12:34.567Z`） |
| `message` | `_msg` | 日志主消息，保持原始中英文全文 |
| `log.level` / `level` | `severity_text` | 转为大写（`DEBUG` / `INFO` / `WARN` / `ERROR`） |
| `service.name` / `app` | `service.name` | 低基数流字段之一 |
| `service.environment` / `env` | `deployment.environment.name` | 低基数流字段之一（如 `prod` / `staging`） |
| `host.name` / `kubernetes.pod.name` | `service.instance.id` | 低基数流字段之一 |
| `trace.id` / `traceId` | `trace_id` | 32 位小写十六进制；**禁止**放入 `_stream_fields` |
| `span.id` / `spanId` | `span_id` | 16 位小写十六进制；**禁止**放入 `_stream_fields` |
| `http.request.id` / `requestId` | `request_id` | 单次请求唯一 ID；**禁止**放入 `_stream_fields` |
| `labels.controller` / 自定义 MDC | `app.controller` | 控制器短类名（如 `OrderController`） |
| `labels.controller_class` / 自定义 MDC | `app.controller_class` | 控制器全限定类名（FQCN） |
| `labels.handler_method` / 自定义 MDC | `app.handler_method` | 控制器方法名（如 `createOrder`） |
| `labels.handler_signature` / 自定义 MDC | `app.handler_signature` | 控制器方法签名 |
| `url.path`（需模板化）/ `http.route` | `http.route` | 路由模板（如 `/api/v1/orders/{orderId}/cancel`） |
| `http.request.method` | `http.request.method` | 顶层字段；切勿在 `http.request` 子对象内重复写入 `method` |
| `http.response.status_code` | `http.response.status_code` | 顶层整数；切勿在 `http.response` 子对象内重复写入 `status_code` |
| `event.duration`（纳秒） / `latency_ms` | `duration_ms` | 统一换算为整数毫秒（ECS `event.duration` 需除以 `1,000,000`） |
| `error.type` | `exception.type` | 异常全限定类名 |
| `error.message` | `exception.message` | 异常消息文本 |
| `error.stack_trace` | `exception.stacktrace` | 完整堆栈字符串 |
| `log.origin.file.name` | `code.filepath` | 异常或调用点源文件名 |
| `log.origin.file.line` | `code.lineno` | 对应行号（整数） |
| `log.logger` / `logger_name` | `log.logger` | Logger 名称 |
| `process.thread.name` / `thread_name` | `thread.name` | 线程名 |

---

## 4. 四维数据一致性对账（Parity Checks）

在双写稳定运行至少 **24–72 小时** 后，按以下四个维度对比 Elasticsearch 与 LogLens（VictoriaLogs）的查询结果。

### 4.1 维度一：按服务与时间桶核对日志总量

**对比目标：** 在相同的固定时间窗口（例如过去 1 小时，排除最近 2 分钟的写入缓冲抖动）内，各服务的总日志条数与 `ERROR` 条数偏差应控制在 **< 0.5%**（理想为 0%）。

```bash
# 1. 查询 LogLens 直方图聚合（获取总条数、ERROR 总数与各时间桶计数）
curl -sS -X POST http://localhost:8080/api/search/histogram \
  -H "Content-Type: application/json" \
  -d '{
    "start": "2026-05-01T07:00:00Z",
    "end": "2026-05-01T08:00:00Z",
    "env": "prod",
    "service": "order-service"
  }' | jq '{total, error_total, warn_total, normal_total, bucket_count: (.buckets | length)}'

# 2. 在 Elasticsearch 执行相同时间窗与服务的 date_histogram + level 聚合进行比对
curl -sS -X POST "http://es-ingest.example.internal:9200/demo-app-logs-*/_search" \
  -H "Content-Type: application/json" \
  -d '{
    "size": 0,
    "query": {
      "bool": {
        "filter": [
          { "range": { "@timestamp": { "gte": "2026-05-01T07:00:00Z", "lte": "2026-05-01T08:00:00Z" } } },
          { "term": { "service.name.keyword": "order-service" } },
          { "term": { "service.environment.keyword": "prod" } }
        ]
      }
    },
    "aggs": {
      "by_level": { "terms": { "field": "log.level.keyword" } }
    }
  }' | jq '{total: .hits.total.value, by_level: .aggregations.by_level.buckets}'
```

### 4.2 维度二：中英文关键词检索一致性

**对比目标：** 抽取高频业务关键词（如中文 `"库存扣减超时"`、英文 `"timed out"`、混合订单号 `"ORD-DEMO-100042"`），验证两边召回条数和核心命中记录一致。

```bash
# 通过 LogLens POST /api/search 检索中文关键词
curl -sS -X POST http://localhost:8080/api/search \
  -H "Content-Type: application/json" \
  -d '{
    "start": "2026-05-01T07:00:00Z",
    "end": "2026-05-01T08:00:00Z",
    "env": "prod",
    "service": "inventory-service",
    "keyword": "库存扣减超时",
    "limit": 20
  }' | jq '{total, matched: (.items | length)}'
```

### 4.3 维度三：控制器与方法错误排行一致性（`POST /api/methods/ranking`）

**对比目标：** 将 LogLens `POST /api/methods/ranking` 返回的 Top N 故障方法与 Elasticsearch `composite` / `terms` 聚合结果逐项比对，确认 `service.name`、`app.controller`、`app.handler_method`、`total`、`error` 与 `error_rate` 一致。

```bash
# 调用 LogLens 方法错误排行接口
curl -sS -X POST http://localhost:8080/api/methods/ranking \
  -H "Content-Type: application/json" \
  -d '{
    "start": "2026-05-01T07:00:00Z",
    "end": "2026-05-01T08:00:00Z",
    "env": "prod",
    "sort_by": "error",
    "limit": 10
  }' | jq '.items'
```

### 4.4 维度四：同一 `trace_id` 跨服务链路完整性对比

**对比目标：** 随机抽取 10–20 条跨服务请求的 `trace_id`（覆盖成功请求与异常请求），比较两边返回的跨度数量、涉及的服务列表及时间先后顺序是否完全一致：

```bash
# 在 LogLens 按 trace_id 正序拉取完整链路日志
curl -sS -X POST http://localhost:8080/api/search \
  -H "Content-Type: application/json" \
  -d '{
    "start": "2026-05-01T00:00:00Z",
    "end": "2026-05-01T23:59:59Z",
    "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
    "order": "asc",
    "limit": 200
  }' | jq '[.items[] | {time: ._time, service: .["service.name"], level: .severity_text, msg: ._msg}]'
```

---

## 5. 灰度放量、ELK 只读冻结与安全下线流程

建议按以下 **四个阶段** 推进迁移，避免一次性“硬切换”：

### 阶段 1：非核心服务金丝雀双写（第 1 周）
- 选择 1–2 个低流量非核心服务（例如测试环境或辅助服务）开启双写。
- 重点观察：采集器 CPU/内存增幅、VictoriaLogs 写入延迟、`_stream_fields` 流数量是否保持低基数、是否存在 `parse_error`。

### 阶段 2：核心高流量服务放量与四维对账（第 2–3 周）
- 逐步将 `order-service`、`payment-service`、`inventory-service`、`user-service` 等核心服务接入双写。
- 连续 7 天执行第 4 节四维一致性对账，并组织研发与值班工程师在日常排障中优先使用 LogLens 控制台。

### 阶段 3：ELK 只读冻结期（第 4–5 周）
- 所有新排障流程切换至 LogLens；Kibana 看板与告警完成迁移或替代。
- 在采集层**关闭**发往 Elasticsearch 的新数据写入，仅保留 Elasticsearch 集群处于**只读状态**（用于查阅尚未过期的历史索引，通常维持 7–14 天或覆盖一个合规保留周期）。

### 阶段 4：ELK 下线准入清单（全部满足方可停机）
在最终关停 Elasticsearch / Kibana 前，请逐项签核以下条件：

- [ ] **写入与查询稳定性：** VictoriaLogs 与 LogLens 连续 14 天无 OOM、无查询超时飙升、无磁盘告警。
- [ ] **对账通过：** 全部核心服务在双写期的总量偏差 < 0.5%，方法排行、关键词检索与链路追踪对账全部通过。
- [ ] **解析质量：** 全量日志的 `parse_error` 比例低于 0.1%，且已知异常格式均已修复。
- [ ] **历史数据覆盖：** 所需保留的历史日志已通过 `docs/log-file-ingestion.md` 流程导入（且已提前调整 `-retentionPeriod`），或已确认 ELK 历史索引超过法定/业务保留期限。
- [ ] **只读观察期零依赖：** ELK 只读冻结期间，Kibana 与 ES 查询访问量降至接近零，无任何自动化脚本、报表或告警依赖 ES。
- [ ] **应急回滚预案留档：** 已备份采集器双写配置模板，确认必要时可在 10 分钟内恢复写入。
