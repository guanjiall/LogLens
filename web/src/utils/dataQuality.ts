// 采集健康与数据质量前端工具函数：时间预设、比率与相对时间格式化、健康状态映射、服务下钻与接口封装

import { ApiError, fetchDataQuality } from '../api/client.ts';
import type {
  DataQualityPreset,
  DataQualityRequest,
  DataQualityResponse,
  DataQualityServiceItem,
  FilterState,
  ServiceHealthStatus,
} from '../types/api.ts';
import { computePresetTimeRange } from './filters.ts';

// 采集健康视图支持的快捷时间范围预设（默认 24h）
export const DATA_QUALITY_PRESETS: ReadonlyArray<{ value: DataQualityPreset; label: string }> = [
  { value: '15m', label: '15m' },
  { value: '1h', label: '1h' },
  { value: '6h', label: '6h' },
  { value: '24h', label: '24h' },
  { value: '3d', label: '3d' },
  { value: '7d', label: '7d' },
];

// 构造 POST /api/analytics/data-quality 请求体
export function buildDataQualityRequest(
  preset: DataQualityPreset,
  env = '',
  service = '',
): DataQualityRequest {
  const req: DataQualityRequest = { preset };
  const trimmedEnv = env.trim();
  const trimmedService = service.trim();
  if (trimmedEnv) {
    req.env = trimmedEnv;
  }
  if (trimmedService) {
    req.service = trimmedService;
  }
  return req;
}

// 将非负整数格式化为千分位计数展示文案
export function formatDataQualityCount(value: number): string {
  if (!Number.isFinite(value) || value <= 0) {
    return '0';
  }
  return Math.floor(value).toLocaleString('en-US');
}

// 将 [0, 1] 比率格式化为保留一位小数的百分比文案（兼容 NaN、负数与越界值）
export function formatDataQualityRate(rate: number): string {
  if (!Number.isFinite(rate) || rate <= 0) {
    return '0.0%';
  }
  const clamped = Math.min(1, rate);
  return `${(clamped * 100).toFixed(1)}%`;
}

// 根据比率返回对应的语义色调，便于在卡片和表格中高亮高错误率或高字段缺失率
export function getRateSeverityTone(rate: number, warnThreshold: number): 'ok' | 'warn' | 'err' {
  if (!Number.isFinite(rate) || rate <= 0) {
    return 'ok';
  }
  if (rate >= warnThreshold * 2) {
    return 'err';
  }
  if (rate >= warnThreshold) {
    return 'warn';
  }
  return 'ok';
}

// 将最近日志时间格式化为易读的中文相对时长（优先基于秒数差，必要时回退至时间戳解析）
export function formatRelativeLogTime(
  lastLogTime: string,
  secondsSinceLastLog?: number,
  now: Date = new Date(),
): string {
  let seconds = typeof secondsSinceLastLog === 'number' && Number.isFinite(secondsSinceLastLog)
    ? secondsSinceLastLog
    : -1;

  if (seconds < 0 && lastLogTime) {
    const parsed = new Date(lastLogTime);
    if (!Number.isNaN(parsed.getTime())) {
      seconds = Math.max(0, Math.floor((now.getTime() - parsed.getTime()) / 1000));
    }
  }

  if (seconds < 0) {
    return '无日志记录';
  }
  if (seconds < 60) {
    return '刚刚';
  }
  if (seconds < 3600) {
    return `${Math.floor(seconds / 60)} 分钟前`;
  }
  if (seconds < 86400) {
    return `${Math.floor(seconds / 3600)} 小时前`;
  }
  return `${Math.floor(seconds / 86400)} 天前`;
}

// 将 RFC3339 时间戳格式化为本地 YYYY-MM-DD HH:mm:ss 精确时间
export function formatExactLogTime(iso: string): string {
  if (!iso || !iso.trim()) {
    return '-';
  }
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return iso;
  }
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

// 映射服务健康状态的中文展示文案与样式色调
export function getHealthStatusMeta(status: ServiceHealthStatus): {
  label: string;
  tone: ServiceHealthStatus;
} {
  switch (status) {
    case 'stale':
      return { label: '静默', tone: 'stale' };
    case 'warning':
      return { label: '告警', tone: 'warning' };
    default:
      return { label: '正常', tone: 'healthy' };
  }
}

// 将后端健康原因编码映射为可读的中文诊断说明
export function formatHealthReason(reason: string): string {
  switch (reason) {
    case 'stale_logs':
      return '超过 1 小时无新日志';
    case 'high_error_rate':
      return 'ERROR 率 >= 5%';
    case 'missing_controller':
      return 'app.controller 缺失率 >= 20%';
    case 'missing_trace_id':
      return 'trace_id 缺失率 >= 20%';
    default:
      return reason;
  }
}

// 点击采集健康表格中的服务行时，构造返回日志检索主视图的目标筛选状态
export function applyServiceHealthDrilldown(
  prev: FilterState,
  item: DataQualityServiceItem,
  preset: DataQualityPreset,
  now: Date = new Date(),
): FilterState {
  const { start, end } = computePresetTimeRange(preset, now);
  return {
    ...prev,
    preset,
    start,
    end,
    bucketFilter: null,
    service: item['service.name'] || '',
    env: item['deployment.environment.name'] ?? '',
    controller: '',
    method: '',
    level: '',
    keyword: '',
  };
}

// 采集健康数据加载结果联合类型，便于组件清晰区分成功、401 与常规错误
export type LoadDataQualityResult =
  | { ok: true; data: DataQualityResponse }
  | { ok: false; error: string; status: number; unauthorized: boolean };

// 调用 POST /api/analytics/data-quality 并统一收敛错误结果
export async function loadDataQuality(
  payload: DataQualityRequest,
  fetcher: typeof fetchDataQuality = fetchDataQuality,
  signal?: AbortSignal,
): Promise<LoadDataQualityResult> {
  try {
    const data = await fetcher(payload, signal);
    return { ok: true, data };
  } catch (err: unknown) {
    if (err instanceof ApiError) {
      return {
        ok: false,
        error: err.message,
        status: err.status,
        unauthorized: err.status === 401,
      };
    }
    return {
      ok: false,
      error: err instanceof Error ? err.message : '采集健康数据加载失败',
      status: 0,
      unauthorized: false,
    };
  }
}
