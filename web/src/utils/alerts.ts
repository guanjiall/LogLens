// 告警规则前端表单校验、载荷构造、权限判定、状态格式化与 API 交互辅助函数

import {
  ApiError,
  createAlertRule,
  deleteAlertRule,
  fetchAlertHistory,
  fetchAlertRules,
  testAlertRule,
  toggleAlertRule,
  updateAlertRule,
} from '../api/client.ts';
import type {
  AlertEventItem,
  AlertHistoryQuery,
  AlertHistoryResponse,
  AlertRuleItem,
  AlertRuleMutationRequest,
  AlertRuleType,
  AuthUser,
  TestAlertRuleResponse,
} from '../types/api.ts';

// 告警规则表单草稿状态（用于新建与编辑表单）
export interface AlertRuleFormDraft {
  name: string;
  rule_type: AlertRuleType;
  service: string;
  env: string;
  keyword: string;
  window_minutes: string;
  threshold: string;
  cooldown_minutes: string;
  webhook_url: string;
  enabled: boolean;
}

// 规则类型选项定义
export const ALERT_RULE_TYPE_OPTIONS: ReadonlyArray<{
  value: AlertRuleType;
  label: string;
  thresholdLabel: string;
  thresholdUnit: string;
  thresholdHint: string;
}> = [
  {
    value: 'error_count',
    label: 'ERROR 数量',
    thresholdLabel: '阈值（条）',
    thresholdUnit: '条',
    thresholdHint: '时间窗口内 ERROR/FATAL 日志条数 >= 阈值时触发',
  },
  {
    value: 'error_rate',
    label: 'ERROR 率',
    thresholdLabel: '阈值（%）',
    thresholdUnit: '%',
    thresholdHint: '时间窗口内 ERROR/FATAL 占比百分比（0 ~ 100）>= 阈值时触发',
  },
  {
    value: 'keyword',
    label: '关键词',
    thresholdLabel: '命中阈值（条）',
    thresholdUnit: '条',
    thresholdHint: '时间窗口内命中关键词的日志条数 >= 阈值时触发',
  },
];

// 合成占位 Webhook 地址（严禁在前端代码中出现任何真实 Webhook 地址）
export const SYNTHETIC_WEBHOOK_PLACEHOLDER = 'https://example.invalid/webhook';

// 判断当前登录用户是否具备告警规则管理（写操作）权限（仅 admin 可写，viewer 只读）
export function canManageAlertRules(user: AuthUser | null | undefined): boolean {
  return Boolean(user && user.role === 'admin' && user.enabled !== false);
}

// 创建新建规则的默认表单草稿
export function createEmptyAlertRuleDraft(initialEnv = '', initialService = ''): AlertRuleFormDraft {
  return {
    name: '',
    rule_type: 'error_count',
    service: initialService,
    env: initialEnv,
    keyword: '',
    window_minutes: '5',
    threshold: '10',
    cooldown_minutes: '15',
    webhook_url: '',
    enabled: true,
  };
}

// 将已有告警规则转换为可编辑的表单草稿
export function alertRuleToFormDraft(rule: AlertRuleItem): AlertRuleFormDraft {
  return {
    name: rule.name,
    rule_type: rule.rule_type,
    service: rule.service || '',
    env: rule.env || '',
    keyword: rule.keyword || '',
    window_minutes: String(rule.window_minutes),
    threshold: String(rule.threshold),
    cooldown_minutes: String(rule.cooldown_minutes),
    webhook_url: rule.webhook_url,
    enabled: rule.enabled,
  };
}

// 校验并构造告警规则创建/更新请求体
export function validateAndBuildAlertRulePayload(
  draft: AlertRuleFormDraft,
): { ok: true; payload: AlertRuleMutationRequest } | { ok: false; error: string } {
  const name = draft.name.trim();
  if (!name) {
    return { ok: false, error: '请输入规则名称' };
  }
  if (name.length > 100) {
    return { ok: false, error: '规则名称不能超过 100 个字符' };
  }

  const ruleType = draft.rule_type;
  if (ruleType !== 'error_count' && ruleType !== 'error_rate' && ruleType !== 'keyword') {
    return { ok: false, error: '请选择有效的规则类型' };
  }

  const service = draft.service.trim();
  const env = draft.env.trim();
  const keyword = ruleType === 'keyword' ? draft.keyword.trim() : '';
  if (ruleType === 'keyword' && !keyword) {
    return { ok: false, error: '关键词告警规则必须填写关键词' };
  }

  const windowMinutes = Number(draft.window_minutes.trim());
  if (!Number.isInteger(windowMinutes) || windowMinutes < 1 || windowMinutes > 10080) {
    return { ok: false, error: '时间窗口必须为 1 ~ 10080 之间的正整数（分钟）' };
  }

  const rawThreshold = draft.threshold.trim();
  const threshold = Number(rawThreshold);
  if (!rawThreshold || !Number.isFinite(threshold) || threshold < 0) {
    return { ok: false, error: '阈值必须为大于等于 0 的有效数字' };
  }
  if (ruleType === 'error_rate' && threshold > 100) {
    return { ok: false, error: 'ERROR 率阈值必须在 0 ~ 100 之间' };
  }

  const rawCooldown = draft.cooldown_minutes.trim();
  const cooldownMinutes = rawCooldown === '' ? 0 : Number(rawCooldown);
  if (!Number.isInteger(cooldownMinutes) || cooldownMinutes < 0 || cooldownMinutes > 10080) {
    return { ok: false, error: '静默期必须为 0 ~ 10080 之间的整数（分钟）' };
  }

  const webhookURL = draft.webhook_url.trim();
  if (!webhookURL) {
    return { ok: false, error: '请输入 Webhook URL' };
  }
  try {
    const parsed = new URL(webhookURL);
    if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
      return { ok: false, error: 'Webhook URL 仅支持 http:// 或 https:// 协议' };
    }
    if (!parsed.hostname) {
      return { ok: false, error: 'Webhook URL 必须包含有效的主机名' };
    }
  } catch {
    return { ok: false, error: 'Webhook URL 格式无效，请输入完整的 http(s):// 地址' };
  }

  return {
    ok: true,
    payload: {
      name,
      rule_type: ruleType,
      service,
      env,
      keyword,
      window_minutes: windowMinutes,
      threshold,
      cooldown_minutes: cooldownMinutes,
      webhook_url: webhookURL,
      enabled: Boolean(draft.enabled),
    },
  };
}

// 获取规则类型的简体中文展示标签与样式色调
export function getAlertRuleTypeMeta(ruleType: string): { label: string; tone: string } {
  switch (ruleType) {
    case 'error_count':
      return { label: 'ERROR 数量', tone: 'count' };
    case 'error_rate':
      return { label: 'ERROR 率', tone: 'rate' };
    case 'keyword':
      return { label: '关键词', tone: 'keyword' };
    default:
      return { label: ruleType || '未知类型', tone: 'count' };
  }
}

// 获取告警历史事件状态的简体中文标签与样式色调
export function getAlertEventStatusMeta(status: string): { label: string; tone: string } {
  switch (status) {
    case 'firing':
      return { label: '告警触发', tone: 'firing' };
    case 'test':
      return { label: '测试发送', tone: 'test' };
    case 'webhook_failed':
      return { label: '推送失败', tone: 'failed' };
    default:
      return { label: status || '未知状态', tone: 'test' };
  }
}

// 格式化规则阈值或指标数值
export function formatAlertMetricValue(ruleType: string, value: number): string {
  if (!Number.isFinite(value)) {
    return '-';
  }
  if (ruleType === 'error_rate') {
    const formatted = Number.isInteger(value) ? String(value) : value.toFixed(2).replace(/\.?0+$/, '');
    return `${formatted}%`;
  }
  const formatted = Number.isInteger(value) ? String(value) : value.toFixed(2).replace(/\.?0+$/, '');
  return `${formatted} 条`;
}

// 格式化规则的作用域展示（服务 / 环境）
export function formatAlertRuleScope(service?: string, env?: string): string {
  const parts: string[] = [];
  if (service && service.trim()) {
    parts.push(`服务: ${service.trim()}`);
  }
  if (env && env.trim()) {
    parts.push(`环境: ${env.trim()}`);
  }
  return parts.length > 0 ? parts.join(' · ') : '全部服务 / 全部环境';
}

// 格式化测试发送结果的提示文案
export function formatTestSendFeedback(res: TestAlertRuleResponse, ruleName: string): {
  level: 'success' | 'error';
  message: string;
} {
  if (res.delivered) {
    return {
      level: 'success',
      message: `规则「${ruleName}」测试 Webhook 发送成功（HTTP ${res.status_code}）`,
    };
  }
  const detail = res.error ? `：${res.error}` : res.status_code ? `（HTTP ${res.status_code}）` : '';
  return {
    level: 'error',
    message: `规则「${ruleName}」测试 Webhook 发送失败${detail}`,
  };
}

// 格式化告警时间戳为本地可读字符串
export function formatAlertTimestamp(iso?: string): string {
  if (!iso || !iso.trim()) {
    return '从未';
  }
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) {
    return iso;
  }
  const pad = (v: number) => String(v).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}

// 统一封装告警列表拉取
export async function loadAlertRules(
  fetcher: typeof fetchAlertRules = fetchAlertRules,
  signal?: AbortSignal,
): Promise<
  | { ok: true; items: AlertRuleItem[] }
  | { ok: false; error: string; unauthorized?: boolean; forbidden?: boolean }
> {
  try {
    const res = await fetcher(signal);
    return { ok: true, items: res.items ?? [] };
  } catch (err: unknown) {
    if (err instanceof ApiError) {
      return {
        ok: false,
        error: err.message,
        unauthorized: err.status === 401,
        forbidden: err.status === 403,
      };
    }
    return { ok: false, error: err instanceof Error ? err.message : '加载告警规则失败' };
  }
}

// 统一封装告警规则创建或编辑提交
export async function submitAlertRuleForm(
  draft: AlertRuleFormDraft,
  editingId: number | null,
  deps: {
    create?: typeof createAlertRule;
    update?: typeof updateAlertRule;
  } = {},
): Promise<
  | { ok: true; item: AlertRuleItem }
  | { ok: false; error: string; unauthorized?: boolean; forbidden?: boolean }
> {
  const validated = validateAndBuildAlertRulePayload(draft);
  if (!validated.ok) {
    return { ok: false, error: validated.error };
  }
  try {
    const createFn = deps.create ?? createAlertRule;
    const updateFn = deps.update ?? updateAlertRule;
    const res =
      editingId !== null
        ? await updateFn(editingId, validated.payload)
        : await createFn(validated.payload);
    return { ok: true, item: res.item };
  } catch (err: unknown) {
    if (err instanceof ApiError) {
      return {
        ok: false,
        error: err.message,
        unauthorized: err.status === 401,
        forbidden: err.status === 403,
      };
    }
    return { ok: false, error: err instanceof Error ? err.message : '保存告警规则失败' };
  }
}

// 统一封装启停切换
export async function submitToggleAlertRule(
  id: number,
  enabled: boolean,
  toggler: typeof toggleAlertRule = toggleAlertRule,
): Promise<{ ok: true; item: AlertRuleItem } | { ok: false; error: string }> {
  try {
    const res = await toggler(id, { enabled });
    return { ok: true, item: res.item };
  } catch (err: unknown) {
    return { ok: false, error: err instanceof Error ? err.message : '切换告警规则状态失败' };
  }
}

// 统一封装删除规则
export async function submitDeleteAlertRule(
  id: number,
  deleter: typeof deleteAlertRule = deleteAlertRule,
): Promise<{ ok: true; deletedId: number } | { ok: false; error: string }> {
  try {
    const res = await deleter(id);
    return { ok: true, deletedId: res.deleted_id };
  } catch (err: unknown) {
    return { ok: false, error: err instanceof Error ? err.message : '删除告警规则失败' };
  }
}

// 统一封装测试发送 Webhook
export async function submitTestAlertRule(
  id: number,
  tester: typeof testAlertRule = testAlertRule,
): Promise<{ ok: true; result: TestAlertRuleResponse } | { ok: false; error: string }> {
  try {
    const res = await tester(id);
    return { ok: true, result: res };
  } catch (err: unknown) {
    return { ok: false, error: err instanceof Error ? err.message : '测试发送告警失败' };
  }
}

// 统一封装告警历史分页拉取
export async function loadAlertHistory(
  query: AlertHistoryQuery = {},
  fetcher: typeof fetchAlertHistory = fetchAlertHistory,
  signal?: AbortSignal,
): Promise<
  | { ok: true; data: AlertHistoryResponse }
  | { ok: false; error: string; unauthorized?: boolean }
> {
  try {
    const data = await fetcher(query, signal);
    return { ok: true, data };
  } catch (err: unknown) {
    if (err instanceof ApiError) {
      return { ok: false, error: err.message, unauthorized: err.status === 401 };
    }
    return { ok: false, error: err instanceof Error ? err.message : '加载告警历史失败' };
  }
}

// 导出类型便于测试引用
export type { AlertEventItem };
