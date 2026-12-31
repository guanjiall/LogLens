// LogLens 前端 API 契约与共享筛选状态类型定义

// 健康检查响应（GET /api/health）
export interface HealthResponse {
  status: string;
  service: string;
  version: string;
  env?: string;
}

// 用户角色类型
export type AuthRole = 'admin' | 'viewer';

// 当前已认证用户信息（GET /api/auth/me、POST /api/auth/login 与 GET /api/admin/users 返回）
export interface AuthUser {
  id: number;
  username: string;
  display_name: string;
  role: AuthRole;
  enabled: boolean;
  created_at?: string;
  updated_at?: string;
  last_login_at?: string;
}

// POST /api/auth/login 请求体
export interface LoginRequest {
  username: string;
  password: string;
}

// POST /api/auth/login 与 GET /api/auth/me 响应体
export interface AuthResponse {
  user: AuthUser;
}

// GET /api/admin/users 响应体
export interface AdminUsersResponse {
  users: AuthUser[];
}

// POST /api/admin/users 请求体
export interface CreateUserRequest {
  username: string;
  display_name?: string;
  password: string;
  role: AuthRole;
  enabled?: boolean;
}

// POST /api/admin/users 响应体
export interface CreateUserResponse {
  user: AuthUser;
}

// PATCH /api/admin/users/{id}/status 请求体
export interface UpdateUserStatusRequest {
  enabled: boolean;
}

// PATCH /api/admin/users/{id}/status 响应体
export interface UpdateUserStatusResponse {
  user: AuthUser;
  revoked_sessions: number;
}

// POST /api/admin/users/{id}/reset-password 请求体
export interface ResetPasswordRequest {
  new_password: string;
}

// POST /api/admin/users/{id}/reset-password 响应体
export interface ResetPasswordResponse {
  status: string;
  user: AuthUser;
  revoked_sessions: number;
}

// POST /api/auth/change-password 请求体
export interface ChangePasswordRequest {
  current_password: string;
  new_password: string;
}

// POST /api/auth/change-password 响应体
export interface ChangePasswordResponse {
  status: string;
  revoked_other_sessions?: number;
}

// 在线会话摘要（GET /api/admin/sessions 返回项，绝不包含 token_hash 或明文令牌）
export interface AdminSessionItem {
  id: number;
  session_prefix: string;
  user_id: number;
  username: string;
  display_name: string;
  role: AuthRole;
  ip?: string;
  user_agent?: string;
  created_at: string;
  expires_at: string;
  is_current: boolean;
}

// GET /api/admin/sessions 响应体
export interface AdminSessionsResponse {
  sessions: AdminSessionItem[];
}

// DELETE /api/admin/sessions/{id} 响应体
export interface RevokeSessionResponse {
  status: string;
  revoked_session_id: number;
  revoked_current: boolean;
}

// DELETE /api/admin/users/{id}/sessions 响应体
export interface RevokeUserSessionsResponse {
  status: string;
  revoked_sessions: number;
  revoked_current: boolean;
}

// 单条脱敏后的审计日志记录（GET /api/admin/audit-logs 返回项）
export interface AdminAuditLogItem {
  id: number;
  actor: string;
  actor_role: string;
  action: string;
  resource: string;
  filter_summary: string;
  details: string;
  status_code: number;
  result_count: number;
  duration_ms: number;
  error_code?: string;
  created_at: string;
}

// 审计日志筛选项分面候选列表
export interface AuditLogFacets {
  actors: string[];
  actions: string[];
}

// GET /api/admin/audit-logs 查询参数
export interface AdminAuditLogsQuery {
  actor?: string;
  action?: string;
  start?: string;
  end?: string;
  page?: number;
  page_size?: number;
  limit?: number;
  offset?: number;
}

// GET /api/admin/audit-logs 分页响应体
export interface AdminAuditLogsResponse {
  items: AdminAuditLogItem[];
  total: number;
  limit: number;
  offset: number;
  page: number;
  page_size: number;
  total_pages: number;
  has_more: boolean;
  facets: AuditLogFacets;
}

// 后端标准错误响应结构
export interface APIErrorPayload {
  error: string;
  code?: string;
}

// 查询时间范围元数据
export interface TimeRangeMetadata {
  start: string;
  end: string;
}

// 单个分面候选值及命中次数
export interface FacetValue {
  value: string;
  hits: number;
}

// POST /api/search/facets 请求体（仅允许已知字段）
export interface FacetsRequest {
  start?: string;
  end?: string;
  env?: string;
  service?: string;
  controller?: string;
  method?: string;
  level?: string;
}

// POST /api/search/facets 响应体
export interface FacetsResponse {
  environments: FacetValue[];
  services: FacetValue[];
  controllers: FacetValue[];
  methods: FacetValue[];
  levels: FacetValue[];
  took_ms: number;
  time_range: TimeRangeMetadata;
}

// POST /api/search/histogram 请求体
export interface HistogramRequest {
  start?: string;
  end?: string;
  env?: string;
  service?: string;
  controller?: string;
  method?: string;
  level?: string;
  keyword?: string;
}

// 单个直方图时间桶聚合数据
export interface HistogramBucket {
  timestamp: string;
  start: string;
  end: string;
  total: number;
  error: number;
  warn: number;
  normal: number;
  error_rate: number;
}

// POST /api/search/histogram 响应体
export interface HistogramResponse {
  buckets: HistogramBucket[];
  interval: string;
  bucket_seconds: number;
  total: number;
  error_total: number;
  warn_total: number;
  normal_total: number;
  error_rate: number;
  took_ms: number;
  time_range: TimeRangeMetadata;
}

// 方法错误排行排序维度
export type RankingSortBy = 'error' | 'error_rate' | 'total';

// POST /api/methods/ranking 请求体
export interface MethodRankingRequest {
  start?: string;
  end?: string;
  env?: string;
  service?: string;
  controller?: string;
  method?: string;
  level?: string;
  keyword?: string;
  limit?: number;
  sort_by?: RankingSortBy;
}

// 方法错误排行单条记录（与后端规范字段保持一致）
export interface MethodRankingItem {
  'service.name': string;
  'app.controller': string;
  'app.controller_class': string;
  'app.handler_method': string;
  'app.handler_signature': string;
  total: number;
  error: number;
  error_rate: number;
}

// POST /api/methods/ranking 响应体
export interface MethodRankingResponse {
  items: MethodRankingItem[];
  limit: number;
  sort_by: RankingSortBy;
  took_ms: number;
  time_range: TimeRangeMetadata;
}

// HTTP 请求快照结构（支持嵌套与扁平化还原）
export interface HTTPRequestSnapshot {
  path?: string;
  headers?: Record<string, string>;
  params?: unknown;
  path_params?: unknown;
  body?: unknown;
  [key: string]: unknown;
}

// HTTP 响应快照结构（支持嵌套与扁平化还原）
export interface HTTPResponseSnapshot {
  headers?: Record<string, string>;
  body?: unknown;
  [key: string]: unknown;
}

// 单条规范化日志记录（POST /api/search 返回项）
export interface LogItem {
  _time: string;
  _msg: string;
  severity_text?: string;
  'deployment.environment.name'?: string;
  'service.name'?: string;
  'service.instance.id'?: string;
  'app.controller'?: string;
  'app.controller_class'?: string;
  'app.handler_method'?: string;
  'app.handler_signature'?: string;
  'http.route'?: string;
  'http.request.method'?: string;
  'http.response.status_code'?: number;
  duration_ms?: number;
  request_id?: string;
  trace_id?: string;
  span_id?: string;
  parent_span_id?: string;
  'exception.type'?: string;
  'exception.message'?: string;
  'exception.stacktrace'?: string;
  'code.filepath'?: string;
  'code.lineno'?: number;
  'http.request'?: HTTPRequestSnapshot | string;
  'http.response'?: HTTPResponseSnapshot | string;
  extra?: Record<string, unknown>;
}

// 日志检索排序方向
export type SearchSortOrder = 'asc' | 'desc';

// POST /api/search 请求体
export interface SearchRequest {
  start?: string;
  end?: string;
  env?: string;
  service?: string;
  controller?: string;
  method?: string;
  level?: string;
  keyword?: string;
  trace_id?: string;
  request_id?: string;
  order?: SearchSortOrder;
  limit?: number;
  offset?: number;
}

// POST /api/search 响应体
export interface SearchResponse {
  items: LogItem[];
  total: number;
  has_more: boolean;
  limit: number;
  offset: number;
  took_ms: number;
  time_range: TimeRangeMetadata;
  logsql?: string;
}

// 支持的日志导出文件格式
export type ExportFormat = 'json' | 'csv';

// 导出结果截断原因
export type ExportTruncationReason = '' | 'row_limit' | 'byte_limit' | 'row_and_byte_limit';

// POST /api/search/export 请求体
export interface ExportLogsRequest {
  time_range?: string;
  preset?: TimePreset;
  start?: string;
  end?: string;
  env?: string;
  service?: string;
  controller?: string;
  controller_class?: string;
  method?: string;
  level?: string;
  keyword?: string;
  trace_id?: string;
  request_id?: string;
  order?: SearchSortOrder;
  format: ExportFormat;
  limit?: number;
}

// POST /api/search/export 解析后的下载结果与截断元数据
export interface ExportLogsResult {
  blob: Blob;
  filename: string;
  format: ExportFormat;
  rowCount: number;
  exportLimit: number;
  maxBytes: number;
  truncated: boolean;
  truncationReason: ExportTruncationReason;
}

// POST /api/search/logsql 请求体
export interface LogsQLRequest {
  time_range?: string;
  preset?: TimePreset;
  start?: string;
  end?: string;
  env?: string;
  service?: string;
  controller?: string;
  controller_class?: string;
  method?: string;
  level?: string;
  keyword?: string;
  trace_id?: string;
  request_id?: string;
  order?: SearchSortOrder;
}

// POST /api/search/logsql 响应体
export interface LogsQLResponse {
  logsql: string;
  time_range: TimeRangeMetadata;
}

// 支持的快捷时间预设及自定义模式
export type TimePreset = '15m' | '1h' | '6h' | '12h' | '24h' | '3d' | '7d' | 'custom';

// 支持的日志级别筛选项
export type LogLevelFilter = '' | 'DEBUG' | 'INFO' | 'WARN' | 'ERROR' | 'FATAL';

// 直方图时间桶交互筛选状态（保存下钻前的时间范围以便一键恢复）
export interface BucketTimeFilter {
  start: string;
  end: string;
  previousPreset: TimePreset;
  previousStart: string;
  previousEnd: string;
}

// 主页面共享筛选状态（直方图、方法排行、日志列表与分面下拉联动共用）
export interface FilterState {
  preset: TimePreset;
  start: string;
  end: string;
  bucketFilter: BucketTimeFilter | null;
  service: string;
  env: string;
  controller: string;
  method: string;
  level: LogLevelFilter;
  keyword: string;
}

// 已保存查询与分享链接允许的白名单安全筛选字段（绝不包含任何敏感凭据）
export interface SavedQueryFilters {
  preset?: TimePreset;
  start?: string;
  end?: string;
  service?: string;
  env?: string;
  controller?: string;
  method?: string;
  level?: LogLevelFilter;
  keyword?: string;
}

// 单条已保存查询记录（GET /api/saved-queries 与 POST /api/saved-queries 返回）
export interface SavedQueryItem {
  id: number;
  name: string;
  description?: string;
  filters: SavedQueryFilters;
  created_at: string;
  updated_at: string;
}

// GET /api/saved-queries 响应体
export interface SavedQueriesListResponse {
  items: SavedQueryItem[];
}

// POST /api/saved-queries 请求体
export interface CreateSavedQueryRequest {
  name: string;
  description?: string;
  filters: SavedQueryFilters;
}

// POST /api/saved-queries 响应体
export interface CreateSavedQueryResponse {
  item: SavedQueryItem;
}

// DELETE /api/saved-queries/{id} 响应体
export interface DeleteSavedQueryResponse {
  status: string;
  deleted_id: number;
}

// 单个服务的采集健康状态枚举
export type ServiceHealthStatus = 'healthy' | 'warning' | 'stale';

// 采集健康视图支持的快捷时间预设
export type DataQualityPreset = '15m' | '1h' | '6h' | '24h' | '3d' | '7d';

// POST /api/analytics/data-quality 请求体
export interface DataQualityRequest {
  start?: string;
  end?: string;
  preset?: DataQualityPreset;
  env?: string;
  service?: string;
}

// 采集健康与数据质量全局汇总指标
export interface DataQualitySummary {
  active_services: number;
  healthy_services: number;
  warning_services: number;
  stale_services: number;
  total_logs: number;
  error_logs: number;
  error_rate: number;
  missing_controller_count: number;
  missing_controller_rate: number;
  missing_trace_id_count: number;
  missing_trace_id_rate: number;
}

// 单个服务（及可选环境维度）的采集健康与数据质量指标
export interface DataQualityServiceItem {
  'service.name': string;
  'deployment.environment.name'?: string;
  health_status: ServiceHealthStatus;
  health_reasons: string[];
  last_log_time: string;
  seconds_since_last_log: number;
  total_logs: number;
  error_logs: number;
  error_rate: number;
  missing_controller_count: number;
  missing_controller_rate: number;
  missing_trace_id_count: number;
  missing_trace_id_rate: number;
}

// POST /api/analytics/data-quality 响应体
export interface DataQualityResponse {
  summary: DataQualitySummary;
  items: DataQualityServiceItem[];
  took_ms: number;
  time_range: TimeRangeMetadata;
}

// 告警规则类型枚举（ERROR 数量 / ERROR 率 / 关键词）
export type AlertRuleType = 'error_count' | 'error_rate' | 'keyword';

// 告警历史事件状态枚举（告警触发 / 测试发送 / 推送失败）
export type AlertEventStatus = 'firing' | 'test' | 'webhook_failed';

// 单条告警规则记录（GET /api/alerts/rules 返回项；viewer 角色下 webhook_url 已脱敏）
export interface AlertRuleItem {
  id: number;
  name: string;
  rule_type: AlertRuleType;
  service: string;
  env: string;
  keyword: string;
  window_minutes: number;
  threshold: number;
  cooldown_minutes: number;
  webhook_url: string;
  enabled: boolean;
  last_evaluated_at?: string;
  last_triggered_at?: string;
  created_at: string;
  updated_at: string;
}

// GET /api/alerts/rules 响应体
export interface AlertRulesListResponse {
  items: AlertRuleItem[];
}

// POST /api/alerts/rules 与 PUT /api/alerts/rules/{id} 请求体
export interface AlertRuleMutationRequest {
  name: string;
  rule_type: AlertRuleType;
  service: string;
  env: string;
  keyword: string;
  window_minutes: number;
  threshold: number;
  cooldown_minutes: number;
  webhook_url: string;
  enabled: boolean;
}

// 创建、更新、启停切换告警规则响应体
export interface AlertRuleMutationResponse {
  item: AlertRuleItem;
}

// POST /api/alerts/rules/{id}/toggle 请求体
export interface ToggleAlertRuleRequest {
  enabled?: boolean;
}

// DELETE /api/alerts/rules/{id} 响应体
export interface DeleteAlertRuleResponse {
  status: string;
  deleted_id: number;
}

// 单条告警触发或测试发送历史事件
export interface AlertEventItem {
  id: number;
  rule_id: number;
  rule_name: string;
  rule_type: AlertRuleType | string;
  status: AlertEventStatus | string;
  metric_value: number;
  threshold: number;
  summary: string;
  webhook_status_code: number;
  webhook_error?: string;
  triggered_at: string;
}

// POST /api/alerts/rules/{id}/test 响应体
export interface TestAlertRuleResponse {
  delivered: boolean;
  status_code: number;
  error?: string;
  event: AlertEventItem;
}

// GET /api/alerts/history 查询参数
export interface AlertHistoryQuery {
  rule_id?: number;
  page?: number;
  page_size?: number;
  limit?: number;
  offset?: number;
}

// GET /api/alerts/history 分页响应体
export interface AlertHistoryResponse {
  items: AlertEventItem[];
  total: number;
  limit: number;
  offset: number;
  page: number;
  page_size: number;
  total_pages: number;
  has_more: boolean;
}

// 链路完整性状态枚举
export type TraceCompletenessStatus = 'complete' | 'warning' | 'incomplete' | 'empty';

// 链路完整性提示编码枚举（无入口 / 无出口 / 断链）
export type TraceCompletenessHintCode = 'missing_entry' | 'missing_exit' | 'broken_chain';

// 单条链路完整性提示结构
export interface TraceCompletenessHint {
  code: TraceCompletenessHintCode | string;
  label: string;
  severity: 'warning' | 'error' | string;
  message: string;
  affected_span_ids?: string[];
}

// 链路完整性分析结论
export interface TraceCompleteness {
  status: TraceCompletenessStatus;
  summary: string;
  hints: TraceCompletenessHint[];
}

// Trace 瀑布图汇总统计
export interface TraceSummary {
  total_nodes: number;
  span_count: number;
  service_count: number;
  error_count: number;
  start_time?: string;
  end_time?: string;
  total_duration_ms: number;
}

// Trace 瀑布图单个时间轴节点
export interface TraceWaterfallNode {
  index: number;
  _time: string;
  _msg: string;
  severity_text?: string;
  'service.name'?: string;
  'app.controller'?: string;
  'app.controller_class'?: string;
  'app.handler_method'?: string;
  'http.route'?: string;
  'http.request.method'?: string;
  'http.response.status_code'?: number;
  duration_ms?: number;
  span_id?: string;
  parent_span_id?: string;
  request_id?: string;
  'exception.type'?: string;
  'code.filepath'?: string;
  'code.lineno'?: number;
  offset_ms: number;
  depth: number;
  is_root: boolean;
  is_error: boolean;
  log: LogItem;
}

// GET /api/traces/{traceId} 响应体
export interface TraceWaterfallResponse {
  trace_id: string;
  summary: TraceSummary;
  completeness: TraceCompleteness;
  nodes: TraceWaterfallNode[];
  took_ms: number;
}

// 存储用量与保留策略支持的时间窗口枚举（上限 30 天）
export type StorageWindow = '7d' | '14d' | '30d';

// 存储容量预警级别枚举（仅只读提示，不触发任何写操作）
export type StorageCapacityLevel = 'healthy' | 'info' | 'warning' | 'critical';

// 存储用量总览信息（来自 GET /api/storage/overview）
export interface StorageOverviewSummary {
  total_storage_bytes: number;
  storage_measured: boolean;
  storage_source: 'victorialogs_metrics' | 'estimated' | string;
  free_disk_space_bytes?: number;
  total_logs: number;
  earliest_log_time: string;
  latest_log_time: string;
  retention_period: string;
  retention_source: string;
  retention_read_only_note: string;
}

// 按服务维度的日志量占比与归因字节数
export interface StorageServiceItem {
  service_name: string;
  log_count: number;
  share_percent: number;
  estimated_bytes: number;
}

// 按天维度的日志量与占比趋势项
export interface StorageDayItem {
  date: string;
  log_count: number;
  share_percent: number;
}

// 只读容量预警提示结构
export interface StorageCapacityAlert {
  level: StorageCapacityLevel;
  title: string;
  message: string;
  usage_percent?: number;
  warn_bytes: number;
  capacity_bytes: number;
  guidance: string;
}

// GET /api/storage/overview 只读响应体
export interface StorageOverviewResponse {
  window: StorageWindow;
  summary: StorageOverviewSummary;
  capacity_alert: StorageCapacityAlert;
  by_service: StorageServiceItem[];
  by_day: StorageDayItem[];
  took_ms: number;
  time_range: TimeRangeMetadata;
}

