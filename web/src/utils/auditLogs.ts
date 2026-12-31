// 管理员审计日志查看器的前端筛选、分页、权限判定与展示辅助函数

import { ApiError, fetchAdminAuditLogs } from '../api/client.ts';
import type {
  AdminAuditLogsQuery,
  AdminAuditLogsResponse,
  AuthUser,
} from '../types/api.ts';

// 审计日志时间快捷预设
export type AuditTimePreset = 'all' | '1h' | '24h' | '7d' | 'custom';

// 审计日志前端筛选表单状态
export interface AuditLogFilterState {
  actor: string;
  action: string;
  timePreset: AuditTimePreset;
  start: string;
  end: string;
  page: number;
  pageSize: number;
}

// 审计操作类型的简体中文标签映射
const AUDIT_ACTION_LABELS: Record<string, string> = {
  'auth.login': '用户登录',
  'auth.logout': '退出登录',
  'auth.change_password': '修改本人密码',
  'logs.search': '日志检索',
  'logs.export': '日志导出',
  'saved_query.create': '创建保存查询',
  'saved_query.delete': '删除保存查询',
  'admin.user.create': '创建用户',
  'admin.user.enable': '启用用户',
  'admin.user.disable': '禁用用户',
  'admin.user.reset_password': '重置用户密码',
  'admin.user.revoke_sessions': '清理用户全部会话',
  'admin.session.revoke': '强制单会话下线',
  'alert_rule.create': '创建告警规则',
  'alert_rule.update': '更新告警规则',
  'alert_rule.delete': '删除告警规则',
  'alert_rule.test': '测试告警规则',
};

// 判断当前用户是否有权访问管理员审计日志查看器（仅 admin 可见）
export function canAccessAuditLogs(user: AuthUser | null | undefined): boolean {
  return Boolean(user && user.role === 'admin' && user.enabled !== false);
}

// 创建默认审计日志筛选状态
export function createDefaultAuditLogFilter(): AuditLogFilterState {
  return {
    actor: '',
    action: '',
    timePreset: 'all',
    start: '',
    end: '',
    page: 1,
    pageSize: 20,
  };
}

// 将快捷时间预设转换为 UTC ISO 起止时间范围
export function computeAuditTimeRange(
  preset: AuditTimePreset,
  now: Date = new Date(),
): { start: string; end: string } {
  if (preset === 'all' || preset === 'custom') {
    return { start: '', end: '' };
  }
  const endMs = now.getTime();
  let durationMs = 24 * 60 * 60 * 1000;
  if (preset === '1h') {
    durationMs = 60 * 60 * 1000;
  } else if (preset === '7d') {
    durationMs = 7 * 24 * 60 * 60 * 1000;
  }
  return {
    start: new Date(endMs - durationMs).toISOString(),
    end: new Date(endMs).toISOString(),
  };
}

// 将本地 datetime-local 输入值转换为 UTC RFC3339 字符串
export function localDateTimeToISO(value: string): string {
  const trimmed = value.trim();
  if (!trimmed) {
    return '';
  }
  const date = new Date(trimmed);
  if (Number.isNaN(date.getTime())) {
    return '';
  }
  return date.toISOString();
}

// 根据前端筛选状态构造 GET /api/admin/audit-logs 请求参数
export function buildAuditLogsQuery(
  state: AuditLogFilterState,
  now: Date = new Date(),
): AdminAuditLogsQuery {
  const query: AdminAuditLogsQuery = {
    page: Math.max(1, Math.floor(state.page || 1)),
    page_size: Math.min(200, Math.max(1, Math.floor(state.pageSize || 20))),
  };

  if (state.actor.trim()) {
    query.actor = state.actor.trim();
  }
  if (state.action.trim()) {
    query.action = state.action.trim();
  }

  if (state.timePreset === 'custom') {
    if (state.start.trim()) {
      query.start = state.start.trim();
    }
    if (state.end.trim()) {
      query.end = state.end.trim();
    }
  } else if (state.timePreset !== 'all') {
    const range = computeAuditTimeRange(state.timePreset, now);
    if (range.start) {
      query.start = range.start;
    }
    if (range.end) {
      query.end = range.end;
    }
  }

  return query;
}

// 计算分页按钮可用状态与展示范围
export function computeAuditPagination(total: number, page: number, pageSize: number): {
  totalPages: number;
  safePage: number;
  canPrev: boolean;
  canNext: boolean;
  startIndex: number;
  endIndex: number;
} {
  const safeSize = Math.max(1, Math.floor(pageSize || 20));
  const safeTotal = Math.max(0, Math.floor(total || 0));
  const totalPages = safeTotal === 0 ? 0 : Math.ceil(safeTotal / safeSize);
  const safePage = totalPages === 0 ? 1 : Math.min(Math.max(1, Math.floor(page || 1)), totalPages);
  const startIndex = safeTotal === 0 ? 0 : (safePage - 1) * safeSize + 1;
  const endIndex = safeTotal === 0 ? 0 : Math.min(safeTotal, safePage * safeSize);

  return {
    totalPages,
    safePage,
    canPrev: safePage > 1,
    canNext: totalPages > 0 && safePage < totalPages,
    startIndex,
    endIndex,
  };
}

// 将审计操作码转换为中文可读名称
export function formatAuditActionLabel(action: string): string {
  const key = action.trim();
  return AUDIT_ACTION_LABELS[key] || key || '未知操作';
}

// 根据 HTTP 状态码返回审计状态胶囊样式等级
export function getAuditStatusTone(statusCode: number): 'ok' | 'warn' | 'err' {
  if (statusCode >= 500) {
    return 'err';
  }
  if (statusCode >= 400) {
    return 'warn';
  }
  return 'ok';
}

// 拆分包含 ***REDACTED*** 的脱敏摘要，便于前端对脱敏占位符进行视觉高亮
export function splitRedactedSegments(text: string): Array<{ text: string; redacted: boolean }> {
  if (!text) {
    return [];
  }
  const token = '***REDACTED***';
  if (!text.includes(token)) {
    return [{ text, redacted: false }];
  }
  const parts = text.split(token);
  const segments: Array<{ text: string; redacted: boolean }> = [];
  parts.forEach((part, idx) => {
    if (part) {
      segments.push({ text: part, redacted: false });
    }
    if (idx < parts.length - 1) {
      segments.push({ text: token, redacted: true });
    }
  });
  return segments;
}

// 拉取管理员审计日志分页数据，统一封装 401/403 与网络错误处理
export async function loadAdminAuditLogs(
  query: AdminAuditLogsQuery,
  fetcher: typeof fetchAdminAuditLogs = fetchAdminAuditLogs,
  signal?: AbortSignal,
): Promise<
  | { ok: true; data: AdminAuditLogsResponse }
  | { ok: false; error: string; status?: number; forbidden?: boolean; unauthorized?: boolean }
> {
  try {
    const data = await fetcher(query, signal);
    return { ok: true, data };
  } catch (err: unknown) {
    if (err instanceof ApiError) {
      return {
        ok: false,
        error: err.message,
        status: err.status,
        forbidden: err.status === 403,
        unauthorized: err.status === 401,
      };
    }
    return {
      ok: false,
      error: err instanceof Error ? err.message : '加载审计日志失败',
    };
  }
}
