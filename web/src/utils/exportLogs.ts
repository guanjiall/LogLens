// 日志导出（JSON/CSV）与安全 LogsQL 复制辅助工具函数

import { ApiError, exportLogs, fetchSafeLogsQL } from '../api/client.ts';
import type {
  ExportFormat,
  ExportLogsRequest,
  ExportLogsResult,
  FilterState,
  LogsQLRequest,
} from '../types/api.ts';
import { getEffectiveTimeRange } from './filters.ts';
import { copyTextToClipboard } from './savedQueries.ts';

// 构造 POST /api/search/export 请求体（自动合并当前有效时间窗口与输入框草稿关键词）
export function buildExportRequest(
  filter: FilterState,
  format: ExportFormat,
  keywordDraft?: string,
): ExportLogsRequest {
  const { start, end } = getEffectiveTimeRange(filter);
  const keyword = (keywordDraft !== undefined ? keywordDraft : filter.keyword).trim();
  const req: ExportLogsRequest = {
    start,
    end,
    format,
    order: 'desc',
  };
  if (filter.env) req.env = filter.env;
  if (filter.service) req.service = filter.service;
  if (filter.controller) req.controller = filter.controller;
  if (filter.method) req.method = filter.method;
  if (filter.level) req.level = filter.level;
  if (keyword) req.keyword = keyword;
  return req;
}

// 构造 POST /api/search/logsql 请求体（与后端导出及检索筛选条件保持完全一致）
export function buildLogsQLRequest(
  filter: FilterState,
  keywordDraft?: string,
): LogsQLRequest {
  const { start, end } = getEffectiveTimeRange(filter);
  const keyword = (keywordDraft !== undefined ? keywordDraft : filter.keyword).trim();
  const req: LogsQLRequest = {
    start,
    end,
    order: 'desc',
  };
  if (filter.env) req.env = filter.env;
  if (filter.service) req.service = filter.service;
  if (filter.controller) req.controller = filter.controller;
  if (filter.method) req.method = filter.method;
  if (filter.level) req.level = filter.level;
  if (keyword) req.keyword = keyword;
  return req;
}

// 将字节上限格式化为易读的中文体积文案（如 10 MB / 512 KB）
export function formatByteLimit(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return '';
  }
  if (bytes >= 1024 * 1024) {
    const mb = bytes / (1024 * 1024);
    return `${Number.isInteger(mb) ? mb : mb.toFixed(1)} MB`;
  }
  if (bytes >= 1024) {
    const kb = bytes / 1024;
    return `${Number.isInteger(kb) ? kb : kb.toFixed(1)} KB`;
  }
  return `${bytes} B`;
}

// 根据导出结果及截断响应头生成清晰的简体中文反馈文案
export function formatExportFeedback(
  result: Pick<
    ExportLogsResult,
    'format' | 'rowCount' | 'exportLimit' | 'maxBytes' | 'truncated' | 'truncationReason'
  >,
): { level: 'success' | 'warning'; message: string } {
  const fmtLabel = result.format.toUpperCase();
  const countText = result.rowCount.toLocaleString();

  if (!result.truncated) {
    if (result.rowCount === 0) {
      return {
        level: 'success',
        message: `当前筛选条件下无匹配日志，已导出空 ${fmtLabel} 文件`,
      };
    }
    return {
      level: 'success',
      message: `已导出 ${countText} 条 ${fmtLabel} 日志（敏感字段已脱敏）`,
    };
  }

  const limitText = result.exportLimit > 0 ? `${result.exportLimit.toLocaleString()} 条` : '上限';
  const byteText = formatByteLimit(result.maxBytes) || '体积上限';

  if (result.truncationReason === 'byte_limit') {
    return {
      level: 'warning',
      message: `已导出 ${countText} 条 ${fmtLabel} 日志：触发单次导出体积上限（${byteText}），结果已安全截断，建议缩小时间范围或补充筛选条件`,
    };
  }
  if (result.truncationReason === 'row_and_byte_limit') {
    return {
      level: 'warning',
      message: `已导出 ${countText} 条 ${fmtLabel} 日志：同时触发最大行数（${limitText}）与体积上限（${byteText}），结果已安全截断，建议缩小时间范围`,
    };
  }
  return {
    level: 'warning',
    message: `已导出 ${countText} 条 ${fmtLabel} 日志：已达到单次最大导出行数上限（${limitText}），结果已截断，建议缩小时间范围或补充筛选条件`,
  };
}

// 在浏览器中触发文件下载并及时释放临时 Object URL
export function triggerBrowserDownload(blob: Blob, filename: string): void {
  if (typeof document === 'undefined' || typeof URL === 'undefined' || !URL.createObjectURL) {
    return;
  }
  const objectUrl = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = objectUrl;
  anchor.download = filename;
  anchor.style.display = 'none';
  document.body.appendChild(anchor);
  anchor.click();
  document.body.removeChild(anchor);
  window.setTimeout(() => {
    URL.revokeObjectURL(objectUrl);
  }, 1000);
}

export type ExecuteExportOutcome =
  | {
      ok: true;
      level: 'success' | 'warning';
      message: string;
      result: ExportLogsResult;
    }
  | {
      ok: false;
      unauthorized: boolean;
      status?: number;
      code?: string;
      message: string;
    };

// 执行日志导出流程：调用后端导出接口、触发浏览器下载并返回中文反馈状态
export async function executeLogExport(
  filter: FilterState,
  format: ExportFormat,
  options?: {
    keywordDraft?: string;
    exporter?: typeof exportLogs;
    downloader?: typeof triggerBrowserDownload;
    signal?: AbortSignal;
  },
): Promise<ExecuteExportOutcome> {
  const exporter = options?.exporter ?? exportLogs;
  const downloader = options?.downloader ?? triggerBrowserDownload;
  const payload = buildExportRequest(filter, format, options?.keywordDraft);

  try {
    const result = await exporter(payload, options?.signal);
    downloader(result.blob, result.filename);
    const feedback = formatExportFeedback(result);
    return {
      ok: true,
      level: feedback.level,
      message: feedback.message,
      result,
    };
  } catch (err: unknown) {
    if (err instanceof ApiError) {
      return {
        ok: false,
        unauthorized: err.status === 401,
        status: err.status,
        code: err.code,
        message: err.message,
      };
    }
    return {
      ok: false,
      unauthorized: false,
      message: err instanceof Error ? err.message : '日志导出失败，请稍后重试',
    };
  }
}

export type ExecuteCopyLogsQLOutcome =
  | {
      ok: true;
      logsql: string;
      message: string;
    }
  | {
      ok: false;
      unauthorized: boolean;
      status?: number;
      code?: string;
      message: string;
    };

// 执行复制安全 LogsQL 流程：始终以后端 /api/search/logsql 返回的安全转义语句作为单一事实来源
export async function executeCopyLogsQL(
  filter: FilterState,
  options?: {
    keywordDraft?: string;
    fetcher?: typeof fetchSafeLogsQL;
    copier?: (text: string) => Promise<boolean>;
    signal?: AbortSignal;
  },
): Promise<ExecuteCopyLogsQLOutcome> {
  const fetcher = options?.fetcher ?? fetchSafeLogsQL;
  const copier = options?.copier ?? copyTextToClipboard;
  const payload = buildLogsQLRequest(filter, options?.keywordDraft);

  try {
    const res = await fetcher(payload, options?.signal);
    const logsql = (res.logsql || '').trim();
    if (!logsql) {
      return {
        ok: false,
        unauthorized: false,
        message: '后端未返回有效的 LogsQL 查询语句',
      };
    }
    const copied = await copier(logsql);
    if (!copied) {
      return {
        ok: false,
        unauthorized: false,
        message: '复制 LogsQL 失败，请检查浏览器剪贴板权限',
      };
    }
    return {
      ok: true,
      logsql,
      message: '已复制后端生成的安全 LogsQL 查询语句',
    };
  } catch (err: unknown) {
    if (err instanceof ApiError) {
      return {
        ok: false,
        unauthorized: err.status === 401,
        status: err.status,
        code: err.code,
        message: err.message,
      };
    }
    return {
      ok: false,
      unauthorized: false,
      message: err instanceof Error ? err.message : '获取安全 LogsQL 失败，请稍后重试',
    };
  }
}
