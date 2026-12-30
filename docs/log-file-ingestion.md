# 存量服务器日志文件采集指南（Fluent Bit & Vector）

本文档说明如何在**不改动或暂不改动存量业务代码**的前提下，使用 **Fluent Bit** 或 **Vector** 将服务器上的现有日志文件（实时增量日志与历史归档日志）采集并写入内部 VictoriaLogs 实例，供 LogLens 统一检索与分析。

---

## 1. 两条最高优先级生产警示（操作前必读）

> ### 警示一：导入历史日志前必须先调大 VictoriaLogs `-retentionPeriod`
>
> VictoriaLogs 默认的数据保留周期较短（`docker-compose.yml` 默认 `VICTORIALOGS_RETENTION_PERIOD=14d`，官方默认值通常为 `7d`）。**如果您准备导入早于当前保留周期的历史日志（例如 30 天、90 天甚至半年前的归档文件），必须在启动导入前先将 VictoriaLogs 的 `-retentionPeriod` 调整为大于历史日志跨度的值（如 `-retentionPeriod=90d` 或 `-retentionPeriod=365d`）并重启 VictoriaLogs。**
>
> 否则，时间戳早于保留窗口的日志将在写入时被直接丢弃，或在后台合并周期中被立即清理！

> ### 警示二：严格遵守 `_stream_fields` 低基数规则
>
> 所有采集器向 VictoriaLogs `/insert/jsonline` 写入数据时，**必须且只能**将以下三个低基数字段配置为 `_stream_fields`：
>
> ```text
> _stream_fields=deployment.environment.name,service.name,service.instance.id
> ```
>
> **严禁**将任何高基数字段或应用层业务字段放入 `_stream_fields`，包括但不限于：
> - `trace_id`、`span_id`、`request_id`
> - 用户 ID、租户 ID、订单 ID
> - 客户端 IP、完整 URL 路径
> - `app.controller`、`app.controller_class`、`app.handler_method`、`app.handler_signature`
>
> 这些字段应作为普通 JSON 键写入，VictoriaLogs 会自动为其建立全文与字段索引；一旦误加入 `_stream_fields`，会导致流数量爆炸（High Cardinality Explosion），严重拖慢写入和查询性能并耗尽内存。

---

## 2. 写入端点与协议约定

VictoriaLogs 仅限内网访问（例如 `http://victorialogs.example.internal:9428`），统一使用 JSON Lines 写入接口：

```text
POST http://victorialogs.example.internal:9428/insert/jsonline?_stream_fields=deployment.environment.name,service.name,service.instance.id&_time_field=_time&_msg_field=_msg
Content-Type: application/stream+json
```

---

## 3. Fluent Bit 采集配置示例

### 3.1 实时采集现有服务器日志文件（JSON Lines + 纯文本混合）

#### 解析器配置：`/etc/fluent-bit/parsers.conf`

```ini
# 解析符合 LogLens 规范的 JSON Lines 日志
[PARSER]
    Name        loglens_json
    Format      json
    Time_Key    _time
    Time_Format %Y-%m-%dT%H:%M:%S.%L%z
    Time_Keep   On

# 解析传统 Spring Boot / Logback 纯文本日志
# 示例行：2026-05-01 08:12:34.567 ERROR [order-service,4bf92f3577b34da6a3ce929d0e0e4736,00f067aa0ba902b7] [http-nio-8080-exec-12] com.demo.order.OrderController : 订单创建失败
[PARSER]
    Name        spring_plaintext
    Format      regex
    Regex       ^(?<_time>\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d{3})?(?:Z|[+-]\d{2}:?\d{2})?)\s+(?<severity_text>TRACE|DEBUG|INFO|WARN|ERROR)\s+\[(?<service_from_log>[^,\]]*),?(?<trace_id>[^,\]]*),?(?<span_id>[^\]]*)\]\s+\[(?<thread_name>[^\]]+)\]\s+(?<log_logger>\S+)\s+:\s+(?<_msg>[\s\S]*)$
    Time_Key    _time
    Time_Format %Y-%m-%d %H:%M:%S.%L
    Time_Keep   On

# 多行 Java 异常堆栈合并规则：以时间戳行作为新日志起始行，后续堆栈行自动合并
[MULTILINE_PARSER]
    name          java_multiline
    type          regex
    flush_timeout 1000
    # 规则 1：匹配以 ISO/常见日期开头的新日志首行
    rule          "start_state"   "/^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}/"  "cont"
    # 规则 2：匹配 Caused by、at ...、... N more 或非时间戳开头的续行
    rule          "cont"          "/^(?!\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}).*/"  "cont"
```

#### 解析失败兜底脚本：`/etc/fluent-bit/scripts/normalize.lua`

```lua
-- 规范化字段并在解析失败时保留原始行、标记 parse_error，绝不静默丢弃日志
function normalize_record(tag, timestamp, record)
    -- 1. 补齐必要的低基数流字段（若日志本身未携带则回退默认值）
    if record["deployment.environment.name"] == nil or record["deployment.environment.name"] == "" then
        record["deployment.environment.name"] = "prod"
    end
    if record["service.name"] == nil or record["service.name"] == "" then
        record["service.name"] = record["service_from_log"] or "order-service"
    end
    if record["service.instance.id"] == nil or record["service.instance.id"] == "" then
        record["service.instance.id"] = os.getenv("HOSTNAME") or "order-service-vm-01"
    end

    -- 2. 映射正则提取的临时键名到规范 Schema 字段
    if record["thread_name"] ~= nil then
        record["thread.name"] = record["thread_name"]
        record["thread_name"] = nil
    end
    if record["log_logger"] ~= nil then
        record["log.logger"] = record["log_logger"]
        record["log_logger"] = nil
    end
    record["service_from_log"] = nil

    -- 3. 若正则或 JSON 解析失败（仅有原始 log 字段且缺少 _msg），保留原始行并打标 parse_error
    if record["_msg"] == nil then
        record["_msg"] = record["log"] or ""
        record["parse_error"] = true
        record["parse_error.reason"] = "unmatched_log_format"
        record["severity_text"] = record["severity_text"] or "INFO"
    end
    record["log"] = nil

    -- 4. 若缺少 _time，使用采集器当前 UTC 时间戳兜底
    if record["_time"] == nil or record["_time"] == "" then
        record["_time"] = os.date("!%Y-%m-%dT%H:%M:%SZ")
    end

    return 1, timestamp, record
end
```

#### 主配置：`/etc/fluent-bit/fluent-bit.conf`

```ini
[SERVICE]
    # 刷新间隔与日志级别
    Flush         1
    Daemon        Off
    Log_Level     info
    Parsers_File  /etc/fluent-bit/parsers.conf

# 输入 1：实时采集 JSON Lines 应用日志
[INPUT]
    Name              tail
    Tag               app.json
    Path              /var/log/demo-apps/order-service/*.jsonl
    Parser            loglens_json
    # 使用 SQLite 数据库持久化文件读取偏移量，进程重启后断点续传
    DB                /var/lib/fluent-bit/tail-json.db
    DB.Sync           Normal
    Mem_Buf_Limit     64MB
    Skip_Long_Lines   Off
    Refresh_Interval  5

# 输入 2：实时采集传统纯文本应用日志（启用多行堆栈合并）
[INPUT]
    Name              tail
    Tag               app.text
    Path              /var/log/demo-apps/payment-service/*.log
    multiline.parser  java_multiline
    DB                /var/lib/fluent-bit/tail-text.db
    DB.Sync           Normal
    Mem_Buf_Limit     64MB
    Skip_Long_Lines   Off
    Refresh_Interval  5

# 过滤器 1：对合并后的纯文本行尝试正则解析（匹配失败时保留原记录，不会丢弃）
[FILTER]
    Name          parser
    Match         app.text
    Key_Name      log
    Parser        spring_plaintext
    Reserve_Data  On
    Preserve_Key  On

# 过滤器 2：字段规范化与 parse_error 兜底打标
[FILTER]
    Name    lua
    Match   app.*
    Script  /etc/fluent-bit/scripts/normalize.lua
    Call    normalize_record

# 输出：批量写入内部 VictoriaLogs（严格限定 3 个低基数 _stream_fields）
[OUTPUT]
    Name               http
    Match              app.*
    Host               victorialogs.example.internal
    Port               9428
    URI                /insert/jsonline?_stream_fields=deployment.environment.name,service.name,service.instance.id&_time_field=_time&_msg_field=_msg
    Format             json_lines
    Json_date_key      false
    Compress           gzip
    Retry_Limit        5
```

### 3.2 Fluent Bit 一次性导入历史日志文件

导入历史文件前，请务必确认 VictoriaLogs `-retentionPeriod` 已覆盖目标历史日期范围，随后使用独立配置文件与独立的 `DB` 偏移量文件执行一次性导入：

```ini
[SERVICE]
    Flush         1
    Log_Level     info
    Parsers_File  /etc/fluent-bit/parsers.conf

[INPUT]
    Name              tail
    Tag               history.import
    # 指向已解压的历史日志目录
    Path              /var/log/demo-archive/2026-04/*.log
    # 从文件头开始完整读取历史日志
    Read_from_Head    true
    # 所有文件读取至末尾后自动退出进程，适合离线批处理
    Exit_On_Eof       true
    multiline.parser  java_multiline
    # 使用独立的偏移量数据库，避免污染实时采集任务
    DB                /var/lib/fluent-bit/history-import-202604.db
    Mem_Buf_Limit     128MB

[FILTER]
    Name          parser
    Match         history.import
    Key_Name      log
    Parser        spring_plaintext
    Reserve_Data  On
    Preserve_Key  On

[FILTER]
    Name    lua
    Match   history.import
    Script  /etc/fluent-bit/scripts/normalize.lua
    Call    normalize_record

[OUTPUT]
    Name               http
    Match              history.import
    Host               victorialogs.example.internal
    Port               9428
    URI                /insert/jsonline?_stream_fields=deployment.environment.name,service.name,service.instance.id&_time_field=_time&_msg_field=_msg
    Format             json_lines
    Json_date_key      false
    Compress           gzip
    Retry_Limit        10
```

---

## 4. Vector 采集配置示例（TOML + VRL）

Vector 内置强大的 **VRL（Vector Remap Language）** 转换引擎，非常适合同时兼容 JSON Lines、纯文本正则/Grok 解析以及精确的 `parse_error` 处理。

### 4.1 实时采集配置：`/etc/vector/vector.toml`

```toml
# 持久化文件偏移量（Checkpoint）的本地数据目录
data_dir = "/var/lib/vector"

# 数据源：实时跟踪服务器上的日志文件
[sources.app_files]
type = "file"
include = [
  "/var/log/demo-apps/order-service/*.jsonl",
  "/var/log/demo-apps/payment-service/*.log",
]
# 实时采集默认从文件末尾开始；若需首次全量读取可改为 "beginning"
read_from = "end"
# 使用文件内容指纹识别文件轮转（对 rename 与 copytruncate 均更稳健）
fingerprint.strategy = "device_and_inode"
# 多行合并：将 Java 异常堆栈合并到以时间戳或 JSON "{" 开头的首行
multiline.start_pattern = '^(\{|"\s*_time"|\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2})'
multiline.mode = "halt_before"
multiline.condition_pattern = '^(\{|"\s*_time"|\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2})'
multiline.timeout_ms = 1000

# 转换层：兼容 JSON Lines 与纯文本正则解析，并在失败时保留原文与标记 parse_error
[transforms.parse_and_normalize]
type = "remap"
inputs = ["app_files"]
source = '''
raw_line = string!(.message)
file_path = string(.file) ?? ""

# 根据路径推断默认服务名（可按目录约定调整）
default_service = "unknown-service"
if contains(file_path, "order-service") {
  default_service = "order-service"
} else if contains(file_path, "payment-service") {
  default_service = "payment-service"
}

# 1. 优先尝试按 JSON Lines 解析
parsed_json, json_err = parse_json(raw_line)
if json_err == null && is_object(parsed_json) {
  . = merge(., parsed_json)
  del(.message)
} else {
  # 2. 非 JSON 时尝试按传统 Spring Boot 纯文本正则解析
  parsed_text, regex_err = parse_regex(
    raw_line,
    r'^(?P<_time>\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(?:\.\d{3})?(?:Z|[+-]\d{2}:?\d{2})?)\s+(?P<severity_text>TRACE|DEBUG|INFO|WARN|ERROR)\s+\[(?P<svc>[^,\]]*),?(?P<trace_id>[^,\]]*),?(?P<span_id>[^\]]*)\]\s+\[(?P<thread>[^\]]+)\]\s+(?P<logger>\S+)\s+:\s+(?P<_msg>[\s\S]*)$'
  )
  if regex_err == null {
    ._time = parsed_text._time
    .severity_text = parsed_text.severity_text
    ._msg = parsed_text._msg
    if parsed_text.svc != "" { ."service.name" = parsed_text.svc }
    if parsed_text.trace_id != "" { .trace_id = parsed_text.trace_id }
    if parsed_text.span_id != "" { .span_id = parsed_text.span_id }
    ."thread.name" = parsed_text.thread
    ."log.logger" = parsed_text.logger
    del(.message)
  } else {
    # 3. 两种格式均解析失败：保留原始行到 _msg，打标 parse_error，绝不丢弃
    ._msg = raw_line
    .parse_error = true
    ."parse_error.reason" = "json_and_regex_parse_failed"
    .severity_text = "INFO"
    del(.message)
  }
}

# 4. 补齐必须存在的低基数流字段与时间戳
if !exists(."deployment.environment.name") || ."deployment.environment.name" == "" {
  ."deployment.environment.name" = get_env_var("DEPLOYMENT_ENV") ?? "prod"
}
if !exists(."service.name") || ."service.name" == "" {
  ."service.name" = default_service
}
if !exists(."service.instance.id") || ."service.instance.id" == "" {
  ."service.instance.id" = get_env_var("HOSTNAME") ?? "demo-vm-01"
}
if !exists(._time) || ._time == "" {
  ._time = format_timestamp!(now(), "%Y-%m-%dT%H:%M:%S%.3fZ")
}

# 清理 Vector 自动附加的冗余字段（保留 log.file.path 便于溯源）
."log.file.path" = file_path
del(.file)
del(.source_type)
'''

# 输出：通过 HTTP 批量写入内部 VictoriaLogs（严格限定 3 个 _stream_fields）
[sinks.victorialogs]
type = "http"
inputs = ["parse_and_normalize"]
uri = "http://victorialogs.example.internal:9428/insert/jsonline?_stream_fields=deployment.environment.name,service.name,service.instance.id&_time_field=_time&_msg_field=_msg"
method = "post"
compression = "gzip"
encoding.codec = "json"
framing.method = "newline_delimited"
request.headers.Content-Type = "application/stream+json"
batch.max_bytes = 1048576
batch.timeout_secs = 2
# 启用磁盘缓冲以应对短暂网络抖动
buffer.type = "disk"
buffer.max_size = 536870912
```

### 4.2 Vector 导入历史日志文件（含 `.gz` 压缩归档）

导入历史文件前请先调大 VictoriaLogs `-retentionPeriod`。导入完成后可用 `Ctrl+C` 或在日志无新增后停止临时任务：

```toml
# 使用独立 data_dir 记录历史导入进度，避免与实时采集冲突
data_dir = "/var/lib/vector-history-import"

[sources.history_files]
type = "file"
include = [
  "/var/log/demo-archive/2026-04/*.log",
  "/var/log/demo-archive/2026-04/*.jsonl",
]
# 历史导入必须从文件开头读取
read_from = "beginning"
# 禁用旧文件忽略阈值，避免跳过数周前的历史文件
ignore_older_secs = 0
multiline.start_pattern = '^(\{|"\s*_time"|\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2})'
multiline.mode = "halt_before"
multiline.condition_pattern = '^(\{|"\s*_time"|\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2})'
multiline.timeout_ms = 1000

# 复用上述 [transforms.parse_and_normalize] 与 [sinks.victorialogs]（inputs 改为 ["history_files"]）
```

---

## 5. `parse_error` 异常处理原则

存量日志经常混杂第三方库输出的非标准行、启动 Banner 或偶发截断行。正确的工程实践是**永不静默丢弃日志**：

1. **保留原文：** 将解析失败的整行文本原样写入 `_msg`。
2. **显式打标：** 设置 `parse_error: true` 与 `parse_error.reason`（例如 `"unmatched_log_format"`）。
3. **补齐流字段：** 仍根据文件路径或主机环境变量补齐 `deployment.environment.name`、`service.name`、`service.instance.id`，确保这些日志在 LogLens 中可按 `parse_error` 筛选出来并持续优化解析规则。

---

## 6. 运维关键实践：Checkpoint、日志轮转与 `.gz` 归档处理

### 6.1 文件偏移量 Checkpoint（断点续传）

- **Fluent Bit：** 必须为每个 `tail` 输入配置独立的 `DB /var/lib/fluent-bit/xxx.db`，并将该目录挂载为持久化卷（避免容器重建丢失偏移量导致重复采集）。
- **Vector：** 必须持久化 `data_dir`（如 `/var/lib/vector`），Vector 会在其中维护文件指纹与读取偏移量。

### 6.2 日志轮转：`rename` vs `copytruncate`

| 轮转方式 | 工作机制 | 对采集器的影响与建议 |
| :--- | :--- | :--- |
| **`rename`（推荐，如 `create` / Logback `TimeBasedRollingPolicy`）** | 将 `app.log` 重命名为 `app.log.2026-05-01` 并创建新 `app.log`（新 inode）。 | **最安全**。Fluent Bit 与 Vector 会继续把旧 inode 读完，同时自动跟踪新文件，几乎零丢失。 |
| **`copytruncate`（不推荐，仅遗留系统使用）** | 先复制文件内容到归档文件，再将原文件大小截断为 0（inode 不变）。 | 在复制与截断之间的毫秒窗口内新写入的日志存在**丢失风险**；且若新文件增长过快超过旧偏移量可能被误判未截断。如必须使用，请将 Vector 的 `fingerprint.strategy` 设为 `checksum`（默认策略）以检测内容变化。 |

### 6.3 压缩 `.gz` 归档文件导入流程

大多数 `tail` / `file` 实时采集源不建议直接跟踪动态生成的 `.gz` 文件。导入历史 `.gz` 归档时，推荐采用以下两种可控方式：

#### 方式 A：流式解压并通过管道直接导入（适用于已是规范 JSON Lines 的 `.gz` 文件）

```bash
# 第一步：确认 VictoriaLogs 的 -retentionPeriod 已覆盖目标历史归档日期
# 第二步：逐个解压并通过 HTTP 流式写入内部 VictoriaLogs（严禁暴露公网端口）
for gz_file in /var/log/demo-archive/2026-04/*.jsonl.gz; do
  echo "正在导入历史归档: ${gz_file}"
  gzip -dc "${gz_file}" | curl -sS --fail-with-body \
    -X POST \
    -H "Content-Type: application/stream+json" \
    --data-binary @- \
    "http://victorialogs.example.internal:9428/insert/jsonline?_stream_fields=deployment.environment.name,service.name,service.instance.id&_time_field=_time&_msg_field=_msg"
done
```

#### 方式 B：解压到临时目录后由 Vector / Fluent Bit 统一解析（适用于纯文本或多行堆栈 `.gz` 文件）

```bash
# 1. 解压到独立临时目录（确保磁盘空间充足）
mkdir -p /tmp/loglens-import-staging
for gz_file in /var/log/demo-archive/2026-04/*.log.gz; do
  base_name="$(basename "${gz_file}" .gz)"
  gzip -dc "${gz_file}" > "/tmp/loglens-import-staging/${base_name}"
done

# 2. 使用 Fluent Bit 一次性历史配置（Read_from_Head=true, Exit_On_Eof=true）执行解析与导入
fluent-bit -c /etc/fluent-bit/history-import.conf

# 3. 验证 LogLens 中历史时间段日志条数一致后，清理临时解压目录
rm -rf /tmp/loglens-import-staging
```
