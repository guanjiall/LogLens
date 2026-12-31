// Trace 瀑布图与链路完整性提示纯工具函数：时间轴比例计算、错误高亮判定、完整性提示渲染与接口调用封装

import { ApiError, fetchTraceWaterfall } from '../api/client.ts';
import type {
  TraceCompleteness,
  TraceCompletenessHint,
  TraceWaterfallNode,
  TraceWaterfallResponse,
} from '../types/api.ts';

// 瀑布图时间条的最小可见宽度百分比（避免 0ms 或极短耗时节点在长链路中不可见）
const MIN_BAR_WIDTH_PCT = 1.6;

// 单个瀑布图时间条的几何定位与展示文案
export interface WaterfallBarMetrics {
  leftPct: number;
  widthPct: number;
  isInstant: boolean;
  offsetLabel: string;
  durationLabel: string;
}

// 时间轴顶部标尺刻度项
export interface TimeAxisTick {
  pct: number;
  label: string;
}

// 完整性提示横幅的展示元信息
export interface CompletenessDisplay {
  variant: 'complete' | 'warning' | 'incomplete' | 'empty';
  badgeText: string;
  title: string;
  hints: Array<{
    code: string;
    label: string;
    severity: 'warning' | 'error';
    message: string;
    affectedSpanIds: string[];
  }>;
}

// 格式化毫秒耗时（小于 1000ms 显示 ms，大于等于 1000ms 显示 s）
export function formatTraceDuration(ms: number | undefined | null): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms < 0) {
    return '-';
  }
  if (ms >= 1000) {
    return `${(ms / 1000).toFixed(2)} s`;
  }
  return `${Math.round(ms)} ms`;
}

// 计算单个瀑布图节点的时间条左偏移与宽度百分比（严格限制在 [0, 100] 内防溢出）
export function computeWaterfallBarMetrics(
  offsetMs: number,
  durationMs: number | undefined,
  totalDurationMs: number,
): WaterfallBarMetrics {
  const safeOffset = Number.isFinite(offsetMs) && offsetMs > 0 ? offsetMs : 0;
  const hasDuration = typeof durationMs === 'number' && Number.isFinite(durationMs) && durationMs >= 0;
  const safeDuration = hasDuration ? durationMs : 0;
  const isInstant = !hasDuration || safeDuration === 0;

  if (!Number.isFinite(totalDurationMs) || totalDurationMs <= 0) {
    return {
      leftPct: 0,
      widthPct: isInstant ? MIN_BAR_WIDTH_PCT : 100,
      isInstant,
      offsetLabel: `+${Math.round(safeOffset)} ms`,
      durationLabel: hasDuration ? formatTraceDuration(safeDuration) : '未记录耗时',
    };
  }

  const rawLeft = (safeOffset / totalDurationMs) * 100;
  const clampedLeft = Math.min(Math.max(rawLeft, 0), 100 - MIN_BAR_WIDTH_PCT);
  const rawWidth = (safeDuration / totalDurationMs) * 100;
  const minOrActual = Math.max(rawWidth, MIN_BAR_WIDTH_PCT);
  const clampedWidth = Math.min(minOrActual, 100 - clampedLeft);

  return {
    leftPct: Number(clampedLeft.toFixed(2)),
    widthPct: Number(Math.max(clampedWidth, 0.5).toFixed(2)),
    isInstant,
    offsetLabel: `+${Math.round(safeOffset)} ms`,
    durationLabel: hasDuration ? formatTraceDuration(safeDuration) : '未记录耗时',
  };
}

// 判断瀑布图节点是否应作为 ERROR 节点以红色高亮展示
export function isWaterfallNodeError(node: TraceWaterfallNode): boolean {
  if (node.is_error) {
    return true;
  }
  const sev = (node.severity_text || '').trim().toUpperCase();
  if (sev === 'ERROR' || sev === 'FATAL') {
    return true;
  }
  const status = node['http.response.status_code'];
  return typeof status === 'number' && status >= 500;
}

// 生成瀑布图顶部时间标尺的 5 等分刻度（0%、25%、50%、75%、100%）
export function buildTimeAxisTicks(totalDurationMs: number): TimeAxisTick[] {
  const safeTotal = Number.isFinite(totalDurationMs) && totalDurationMs > 0 ? totalDurationMs : 0;
  const fractions = [0, 0.25, 0.5, 0.75, 1];
  return fractions.map((f) => ({
    pct: f * 100,
    label: formatTraceDuration(safeTotal * f),
  }));
}

// 将后端链路完整性结构转换为 UI 渲染所需的横幅样式与结构化提示项
export function getCompletenessDisplay(completeness: TraceCompleteness): CompletenessDisplay {
  const hints = (completeness.hints || []).map((h: TraceCompletenessHint) => ({
    code: h.code,
    label: h.label || h.code,
    severity: (h.severity === 'error' ? 'error' : 'warning') as 'warning' | 'error',
    message: h.message,
    affectedSpanIds: Array.isArray(h.affected_span_ids) ? h.affected_span_ids : [],
  }));

  switch (completeness.status) {
    case 'complete':
      return {
        variant: 'complete',
        badgeText: '链路完整',
        title: completeness.summary || '链路完整：已关联入口、父子 Span 与响应出口',
        hints,
      };
    case 'incomplete':
      return {
        variant: 'incomplete',
        badgeText: '链路不完整',
        title: completeness.summary || '检测到链路不完整或存在断链',
        hints,
      };
    case 'warning':
      return {
        variant: 'warning',
        badgeText: '完整性告警',
        title: completeness.summary || '检测到链路完整性告警',
        hints,
      };
    default:
      return {
        variant: 'empty',
        badgeText: '无链路记录',
        title: completeness.summary || '未检索到该 trace_id 对应的链路日志',
        hints,
      };
  }
}

export type LoadTraceWaterfallResult =
  | { ok: true; data: TraceWaterfallResponse }
  | { ok: false; error: string; unauthorized: boolean };

// 封装 Trace 瀑布图拉取逻辑，便于组件调用与单测隔离验证（支持 401 识别）
export async function loadTraceWaterfall(
  traceId: string,
  fetcher: (id: string, signal?: AbortSignal) => Promise<TraceWaterfallResponse> = fetchTraceWaterfall,
  signal?: AbortSignal,
): Promise<LoadTraceWaterfallResult> {
  const trimmed = traceId.trim();
  if (!trimmed) {
    return { ok: false, error: '当前日志缺少有效的 trace_id', unauthorized: false };
  }
  try {
    const data = await fetcher(trimmed, signal);
    return { ok: true, data };
  } catch (err: unknown) {
    const unauthorized = err instanceof ApiError && err.status === 401;
    const message = err instanceof Error ? err.message : '加载 Trace 瀑布图失败';
    return { ok: false, error: message, unauthorized };
  }
}
