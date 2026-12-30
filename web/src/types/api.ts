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

// 当前已认证用户信息（GET /api/auth/me 与 POST /api/auth/login 返回）
export interface AuthUser {
  id: number;
  username: string;
  display_name: string;
  role: AuthRole;
  enabled: boolean;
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
