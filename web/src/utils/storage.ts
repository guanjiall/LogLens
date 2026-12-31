// 存储用量与保留策略前端工具函数：字节/百分比/时间格式化、容量预警状态映射、只读说明与 API 调用封装

import { ApiError, fetchStorageOverview } from '../api/client.ts';
import type {
  StorageCapacityLevel,
  StorageDayItem,
  StorageOverviewResponse,
  StorageWindow,
} from '../types/api.ts';

// 存储用量统计支持的时间窗口选项（默认 14d，最大上限 30d）
export const STORAGE_WINDOWS: ReadonlyArray<{ value: StorageWindow; label: string }> = [
  { value: '7d', label: '最近 7 天' },
  { value: '14d', label: '最近 14 天' },
  { value: '30d', label: '最近 30 天' },
];

// 将字节数格式化为易读的 B / KB / MB / GB / TB 文案，安全处理负数、NaN 与无穷大
export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return '0 B';
  }
  const units = ['B', 'KB', 'MB', 'GB', 'TB'];
  let value = bytes;
  let unitIndex = 0;
  while (value >= 1024 && unitIndex < units.length - 1) {
    value /= 1024;
    unitIndex++;
  }
  if (unitIndex === 0) {
    return `${Math.round(value)} B`;
  }
  return `${value >= 100 ? value.toFixed(0) : value >= 10 ? value.toFixed(1) : value.toFixed(2)} ${units[unitIndex]}`;
}

// 将 0 ~ 100 范围内的占比数值格式化为保留一位小数的百分比文案
export function formatSharePercent(percent: number): string {
  if (!Number.isFinite(percent) || percent <= 0) {
    return '0.0%';
  }
  const clamped = Math.min(100, percent);
  return `${clamped.toFixed(1)}%`;
}

// 将非负整数日志条数格式化为千分位文案
export function formatStorageLogCount(count: number): string {
  if (!Number.isFinite(count) || count <= 0) {
    return '0';
  }
  return Math.floor(count).toLocaleString('en-US');
}

// 将 RFC3339 时间戳格式化为本地 YYYY-MM-DD HH:mm:ss 展示文案
export function formatStorageTime(iso: string): string {
  if (!iso || !iso.trim()) {
    return '暂无数据';
  }
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) {
    return iso;
  }
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`;
}

// 将容量预警级别映射为中文标签与样式色调
export function getCapacityAlertMeta(level: StorageCapacityLevel): {
  label: string;
  tone: StorageCapacityLevel;
} {
  switch (level) {
    case 'critical':
      return { label: '容量告急', tone: 'critical' };
    case 'warning':
      return { label: '容量预警', tone: 'warning' };
    case 'info':
      return { label: '只读提示', tone: 'info' };
    default:
      return { label: '容量健康', tone: 'healthy' };
  }
}

// 将存储占用数据来源映射为中文说明标签
export function getStorageSourceLabel(source: string, measured: boolean): string {
  if (measured || source === 'victorialogs_metrics') {
    return 'VictoriaLogs 实测';
  }
  return '基于日志条数估算';
}

// 将保留策略配置来源映射为中文说明标签
export function getRetentionSourceLabel(source: string): string {
  switch (source) {
    case 'env':
      return '服务端环境变量配置';
    case 'config':
      return '服务端运行时配置';
    default:
      return '系统默认参考值';
  }
}

// 计算按天趋势柱状图单日高度百分比（至少 4% 以便非零柱体可见，全零时返回 0%）
export function computeDayBarHeightPercent(dayCount: number, maxDayCount: number): number {
  if (!Number.isFinite(dayCount) || !Number.isFinite(maxDayCount) || dayCount <= 0 || maxDayCount <= 0) {
    return 0;
  }
  const ratio = (dayCount / maxDayCount) * 100;
  return Math.max(4, Math.min(100, Math.round(ratio)));
}

// 计算按天趋势数组中的单日最大日志量
export function getMaxDailyLogCount(items: ReadonlyArray<StorageDayItem>): number {
  let max = 0;
  for (const item of items) {
    if (Number.isFinite(item.log_count) && item.log_count > max) {
      max = item.log_count;
    }
  }
  return max;
}

// 存储概览数据加载结果联合类型，便于组件清晰区分成功、401 与常规错误
export type LoadStorageOverviewResult =
  | { ok: true; data: StorageOverviewResponse }
  | { ok: false; error: string; status: number; unauthorized: boolean };

// 调用 GET /api/storage/overview 并统一收敛错误结果
export async function loadStorageOverview(
  window: StorageWindow = '14d',
  fetcher: typeof fetchStorageOverview = fetchStorageOverview,
  signal?: AbortSignal,
): Promise<LoadStorageOverviewResult> {
  try {
    const data = await fetcher(window, signal);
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
      error: err instanceof Error ? err.message : '存储用量与保留策略数据加载失败',
      status: 0,
      unauthorized: false,
    };
  }
}
