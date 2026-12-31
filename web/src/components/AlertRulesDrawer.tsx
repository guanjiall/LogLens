// 告警规则管理与告警历史抽屉组件：admin 支持新建/编辑/启停/测试发送/删除，viewer 提供脱敏只读视图

import { useCallback, useEffect, useMemo, useState, type FormEvent } from 'react';
import { isAbortError } from '../api/client.ts';
import type {
  AlertEventItem,
  AlertRuleItem,
  AlertRuleType,
  AuthUser,
} from '../types/api.ts';
import {
  ALERT_RULE_TYPE_OPTIONS,
  alertRuleToFormDraft,
  canManageAlertRules,
  createEmptyAlertRuleDraft,
  formatAlertMetricValue,
  formatAlertRuleScope,
  formatAlertTimestamp,
  formatTestSendFeedback,
  getAlertEventStatusMeta,
  getAlertRuleTypeMeta,
  loadAlertHistory,
  loadAlertRules,
  submitAlertRuleForm,
  submitDeleteAlertRule,
  submitTestAlertRule,
  submitToggleAlertRule,
  SYNTHETIC_WEBHOOK_PLACEHOLDER,
  type AlertRuleFormDraft,
} from '../utils/alerts.ts';

export type AlertDrawerTab = 'rules' | 'history';

interface AlertRulesDrawerProps {
  open: boolean;
  currentUser: AuthUser;
  initialEnv?: string;
  initialService?: string;
  availableServices: string[];
  availableEnvs: string[];
  onClose: () => void;
}

const HISTORY_PAGE_SIZE = 20;

export function AlertRulesDrawer({
  open,
  currentUser,
  initialEnv = '',
  initialService = '',
  availableServices,
  availableEnvs,
  onClose,
}: AlertRulesDrawerProps) {
  const isAdmin = canManageAlertRules(currentUser);

  const [activeTab, setActiveTab] = useState<AlertDrawerTab>('rules');

  // 告警规则列表状态
  const [rules, setRules] = useState<AlertRuleItem[]>([]);
  const [rulesLoading, setRulesLoading] = useState(false);
  const [rulesError, setRulesError] = useState<string | null>(null);

  // 新建 / 编辑表单状态（仅 admin 可打开）
  const [formOpen, setFormOpen] = useState(false);
  const [editingRuleId, setEditingRuleId] = useState<number | null>(null);
  const [draft, setDraft] = useState<AlertRuleFormDraft>(() =>
    createEmptyAlertRuleDraft(initialEnv, initialService),
  );
  const [formError, setFormError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  // 操作反馈与行级忙碌状态
  const [feedback, setFeedback] = useState<{ level: 'success' | 'error'; message: string } | null>(
    null,
  );
  const [busyRuleId, setBusyRuleId] = useState<number | null>(null);
  const [testingRuleId, setTestingRuleId] = useState<number | null>(null);

  // 告警历史状态
  const [historyItems, setHistoryItems] = useState<AlertEventItem[]>([]);
  const [historyTotal, setHistoryTotal] = useState(0);
  const [historyPage, setHistoryPage] = useState(1);
  const [historyTotalPages, setHistoryTotalPages] = useState(0);
  const [historyRuleFilter, setHistoryRuleFilter] = useState<string>('');
  const [historyLoading, setHistoryLoading] = useState(false);
  const [historyError, setHistoryError] = useState<string | null>(null);
  const [historyRefreshTick, setHistoryRefreshTick] = useState(0);

  // 拉取告警规则列表
  const refreshRules = useCallback(async (signal?: AbortSignal) => {
    setRulesLoading(true);
    setRulesError(null);
    try {
      const result = await loadAlertRules(undefined, signal);
      if (signal?.aborted) {
        return;
      }
      if (result.ok) {
        setRules(result.items);
      } else if (!result.unauthorized) {
        setRulesError(result.error);
      }
    } catch (err: unknown) {
      if (!isAbortError(err)) {
        setRulesError(err instanceof Error ? err.message : '加载告警规则失败');
      }
    } finally {
      if (!signal?.aborted) {
        setRulesLoading(false);
      }
    }
  }, []);

  // 拉取告警历史记录
  const refreshHistory = useCallback(
    async (page: number, ruleIdStr: string, signal?: AbortSignal) => {
      setHistoryLoading(true);
      setHistoryError(null);
      try {
        const parsedRuleId = ruleIdStr.trim() ? Number(ruleIdStr.trim()) : undefined;
        const result = await loadAlertHistory(
          {
            rule_id: parsedRuleId && Number.isFinite(parsedRuleId) ? parsedRuleId : undefined,
            page,
            page_size: HISTORY_PAGE_SIZE,
          },
          undefined,
          signal,
        );
        if (signal?.aborted) {
          return;
        }
        if (result.ok) {
          setHistoryItems(result.data.items);
          setHistoryTotal(result.data.total);
          setHistoryTotalPages(result.data.total_pages);
        } else if (!result.unauthorized) {
          setHistoryError(result.error);
        }
      } catch (err: unknown) {
        if (!isAbortError(err)) {
          setHistoryError(err instanceof Error ? err.message : '加载告警历史失败');
        }
      } finally {
        if (!signal?.aborted) {
          setHistoryLoading(false);
        }
      }
    },
    [],
  );

  // 打开抽屉时加载规则列表并重置反馈状态
  useEffect(() => {
    if (!open) {
      return;
    }
    setFeedback(null);
    setFormError(null);
    const controller = new AbortController();
    void refreshRules(controller.signal);
    return () => controller.abort();
  }, [open, refreshRules]);

  // 切换到告警历史页签或筛选/翻页变更时加载历史数据
  useEffect(() => {
    if (!open || activeTab !== 'history') {
      return;
    }
    const controller = new AbortController();
    void refreshHistory(historyPage, historyRuleFilter, controller.signal);
    return () => controller.abort();
  }, [open, activeTab, historyPage, historyRuleFilter, historyRefreshTick, refreshHistory]);

  // 按 Escape 关闭抽屉
  useEffect(() => {
    if (!open) {
      return;
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        onClose();
      }
    };
    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [open, onClose]);

  const currentTypeOption = useMemo(
    () =>
      ALERT_RULE_TYPE_OPTIONS.find((opt) => opt.value === draft.rule_type) ??
      ALERT_RULE_TYPE_OPTIONS[0],
    [draft.rule_type],
  );

  if (!open) {
    return null;
  }

  // 打开新建规则表单
  const handleOpenCreateForm = () => {
    if (!isAdmin) {
      return;
    }
    setEditingRuleId(null);
    setDraft(createEmptyAlertRuleDraft(initialEnv, initialService));
    setFormError(null);
    setFeedback(null);
    setFormOpen(true);
  };

  // 打开编辑规则表单
  const handleOpenEditForm = (rule: AlertRuleItem) => {
    if (!isAdmin) {
      return;
    }
    setEditingRuleId(rule.id);
    setDraft(alertRuleToFormDraft(rule));
    setFormError(null);
    setFeedback(null);
    setFormOpen(true);
  };

  // 提交新建或编辑表单
  const handleSubmitForm = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!isAdmin || saving) {
      return;
    }
    setFormError(null);
    setFeedback(null);
    setSaving(true);
    const result = await submitAlertRuleForm(draft, editingRuleId);
    setSaving(false);
    if (!result.ok) {
      setFormError(result.error);
      return;
    }
    setFeedback({
      level: 'success',
      message:
        editingRuleId !== null
          ? `已更新告警规则「${result.item.name}」`
          : `已创建告警规则「${result.item.name}」`,
    });
    setFormOpen(false);
    setEditingRuleId(null);
    void refreshRules();
  };

  // 切换规则启用 / 停用状态
  const handleToggleRule = async (rule: AlertRuleItem) => {
    if (!isAdmin || busyRuleId !== null) {
      return;
    }
    setFeedback(null);
    setBusyRuleId(rule.id);
    const result = await submitToggleAlertRule(rule.id, !rule.enabled);
    setBusyRuleId(null);
    if (!result.ok) {
      setFeedback({ level: 'error', message: result.error });
      return;
    }
    setRules((prev) => prev.map((item) => (item.id === rule.id ? result.item : item)));
    setFeedback({
      level: 'success',
      message: `规则「${result.item.name}」已${result.item.enabled ? '启用' : '停用'}`,
    });
  };

  // 发送测试告警 Webhook
  const handleTestRule = async (rule: AlertRuleItem) => {
    if (!isAdmin || testingRuleId !== null) {
      return;
    }
    setFeedback(null);
    setTestingRuleId(rule.id);
    const result = await submitTestAlertRule(rule.id);
    setTestingRuleId(null);
    if (!result.ok) {
      setFeedback({ level: 'error', message: result.error });
      return;
    }
    setFeedback(formatTestSendFeedback(result.result, rule.name));
    setHistoryRefreshTick((t) => t + 1);
  };

  // 删除告警规则
  const handleDeleteRule = async (rule: AlertRuleItem) => {
    if (!isAdmin || busyRuleId !== null) {
      return;
    }
    if (
      typeof window !== 'undefined' &&
      !window.confirm(`确定要删除告警规则「${rule.name}」吗？历史告警事件将会保留。`)
    ) {
      return;
    }
    setFeedback(null);
    setBusyRuleId(rule.id);
    const result = await submitDeleteAlertRule(rule.id);
    setBusyRuleId(null);
    if (!result.ok) {
      setFeedback({ level: 'error', message: result.error });
      return;
    }
    setRules((prev) => prev.filter((item) => item.id !== rule.id));
    if (editingRuleId === rule.id) {
      setFormOpen(false);
      setEditingRuleId(null);
    }
    setFeedback({ level: 'success', message: `已删除告警规则「${rule.name}」` });
  };

  return (
    <div
      className="drawer-backdrop"
      role="presentation"
      onClick={(event) => {
        if (event.target === event.currentTarget) {
          onClose();
        }
      }}
    >
      <aside
        className="detail-drawer alert-rules-drawer"
        role="dialog"
        aria-modal="true"
        aria-label="告警规则与历史"
      >
        {/* 抽屉头部 */}
        <div className="drawer-header">
          <div className="drawer-header-main">
            <h2 className="drawer-title">告警规则</h2>
            <p className="drawer-subtitle">
              基于安全 LogsQL 周期评估 ERROR 数量、ERROR 率与关键词告警，并通过 Webhook 推送通知
            </p>
          </div>
          <div className="drawer-header-actions">
            {activeTab === 'rules' && isAdmin && (
              <button
                type="button"
                className="btn-primary btn-sm"
                onClick={formOpen ? () => setFormOpen(false) : handleOpenCreateForm}
              >
                {formOpen ? '收起表单' : '+ 新建规则'}
              </button>
            )}
            <button
              type="button"
              className="btn-secondary btn-sm"
              onClick={() => {
                if (activeTab === 'rules') {
                  void refreshRules();
                } else {
                  setHistoryRefreshTick((t) => t + 1);
                }
              }}
              disabled={activeTab === 'rules' ? rulesLoading : historyLoading}
            >
              {(activeTab === 'rules' ? rulesLoading : historyLoading) ? '刷新中...' : '刷新'}
            </button>
            <button
              type="button"
              className="drawer-close-btn"
              onClick={onClose}
              aria-label="关闭告警规则面板"
            >
              ✕
            </button>
          </div>
        </div>

        {/* 双页签切换：告警规则 / 告警历史 */}
        <div className="drawer-tabs" role="tablist" aria-label="告警管理页签">
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'rules'}
            className={`drawer-tab-btn ${activeTab === 'rules' ? 'active' : ''}`}
            onClick={() => setActiveTab('rules')}
          >
            <span>告警规则</span>
            <span className="drawer-tab-count">{rules.length}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'history'}
            className={`drawer-tab-btn ${activeTab === 'history' ? 'active' : ''}`}
            onClick={() => setActiveTab('history')}
          >
            <span>告警历史</span>
            {historyTotal > 0 && <span className="drawer-tab-count">{historyTotal}</span>}
          </button>
        </div>

        {/* 主内容区 */}
        <div className="drawer-body alert-drawer-body">
          {/* viewer 只读提示横幅 */}
          {!isAdmin && (
            <div className="alert-readonly-banner" role="status">
              当前账号为只读权限（viewer），仅可查看告警规则与告警历史；Webhook 地址敏感部分已自动脱敏。
            </div>
          )}

          {/* 全局操作成功 / 失败反馈 */}
          {feedback && (
            <div
              className={`alert-feedback-banner ${feedback.level === 'success' ? 'is-success' : 'is-error'}`}
              role="status"
            >
              <span>{feedback.message}</span>
              <button
                type="button"
                className="alert-feedback-dismiss"
                onClick={() => setFeedback(null)}
                aria-label="关闭提示"
              >
                ✕
              </button>
            </div>
          )}

          {activeTab === 'rules' ? (
            <>
              {/* 管理员新建 / 编辑规则表单 */}
              {isAdmin && formOpen && (
                <form className="alert-form-card" onSubmit={handleSubmitForm} noValidate>
                  <div className="alert-form-header">
                    <h3 className="alert-form-title">
                      {editingRuleId !== null ? `编辑告警规则 #${editingRuleId}` : '新建告警规则'}
                    </h3>
                    <button
                      type="button"
                      className="btn-secondary btn-sm"
                      onClick={() => {
                        setFormOpen(false);
                        setEditingRuleId(null);
                        setFormError(null);
                      }}
                    >
                      取消
                    </button>
                  </div>

                  {formError && (
                    <div className="alert-form-error" role="alert">
                      {formError}
                    </div>
                  )}

                  <div className="alert-form-grid">
                    <label className="alert-field">
                      <span className="alert-field-label">规则名称 *</span>
                      <input
                        type="text"
                        className="filter-input"
                        placeholder="例如：生产订单服务 ERROR 激增告警"
                        value={draft.name}
                        onChange={(e) => setDraft((prev) => ({ ...prev, name: e.target.value }))}
                        maxLength={100}
                        required
                      />
                    </label>

                    <label className="alert-field">
                      <span className="alert-field-label">规则类型 *</span>
                      <select
                        className="filter-select"
                        value={draft.rule_type}
                        onChange={(e) =>
                          setDraft((prev) => ({
                            ...prev,
                            rule_type: e.target.value as AlertRuleType,
                          }))
                        }
                      >
                        {ALERT_RULE_TYPE_OPTIONS.map((opt) => (
                          <option key={opt.value} value={opt.value}>
                            {opt.label}
                          </option>
                        ))}
                      </select>
                    </label>

                    <label className="alert-field">
                      <span className="alert-field-label">服务（service.name，留空表示全部）</span>
                      <input
                        type="text"
                        className="filter-input"
                        list="alert-service-options"
                        placeholder="例如：order-service"
                        value={draft.service}
                        onChange={(e) => setDraft((prev) => ({ ...prev, service: e.target.value }))}
                      />
                      <datalist id="alert-service-options">
                        {availableServices.map((svc) => (
                          <option key={svc} value={svc} />
                        ))}
                      </datalist>
                    </label>

                    <label className="alert-field">
                      <span className="alert-field-label">
                        环境（deployment.environment.name，留空表示全部）
                      </span>
                      <input
                        type="text"
                        className="filter-input"
                        list="alert-env-options"
                        placeholder="例如：prod"
                        value={draft.env}
                        onChange={(e) => setDraft((prev) => ({ ...prev, env: e.target.value }))}
                      />
                      <datalist id="alert-env-options">
                        {availableEnvs.map((env) => (
                          <option key={env} value={env} />
                        ))}
                      </datalist>
                    </label>

                    {draft.rule_type === 'keyword' && (
                      <label className="alert-field alert-field-full">
                        <span className="alert-field-label">匹配关键词 *</span>
                        <input
                          type="text"
                          className="filter-input"
                          placeholder="例如：支付网关超时 或 NullPointerException（将通过 LogsQL 安全转义）"
                          value={draft.keyword}
                          onChange={(e) =>
                            setDraft((prev) => ({ ...prev, keyword: e.target.value }))
                          }
                          maxLength={256}
                          required
                        />
                      </label>
                    )}

                    <label className="alert-field">
                      <span className="alert-field-label">时间窗口（分钟）*</span>
                      <input
                        type="number"
                        className="filter-input"
                        min={1}
                        max={10080}
                        step={1}
                        value={draft.window_minutes}
                        onChange={(e) =>
                          setDraft((prev) => ({ ...prev, window_minutes: e.target.value }))
                        }
                        required
                      />
                    </label>

                    <label className="alert-field">
                      <span className="alert-field-label">{currentTypeOption.thresholdLabel} *</span>
                      <input
                        type="number"
                        className="filter-input"
                        min={0}
                        max={draft.rule_type === 'error_rate' ? 100 : undefined}
                        step={draft.rule_type === 'error_rate' ? '0.1' : '1'}
                        value={draft.threshold}
                        onChange={(e) =>
                          setDraft((prev) => ({ ...prev, threshold: e.target.value }))
                        }
                        required
                      />
                      <span className="alert-field-hint">{currentTypeOption.thresholdHint}</span>
                    </label>

                    <label className="alert-field">
                      <span className="alert-field-label">静默期 / 冷却时间（分钟）</span>
                      <input
                        type="number"
                        className="filter-input"
                        min={0}
                        max={10080}
                        step={1}
                        value={draft.cooldown_minutes}
                        onChange={(e) =>
                          setDraft((prev) => ({ ...prev, cooldown_minutes: e.target.value }))
                        }
                      />
                      <span className="alert-field-hint">
                        触发后在该时长内不重复推送同一规则告警（0 表示不静默）
                      </span>
                    </label>

                    <label className="alert-field alert-field-checkbox">
                      <input
                        type="checkbox"
                        checked={draft.enabled}
                        onChange={(e) =>
                          setDraft((prev) => ({ ...prev, enabled: e.target.checked }))
                        }
                      />
                      <span>保存后立即启用该告警规则</span>
                    </label>

                    <label className="alert-field alert-field-full">
                      <span className="alert-field-label">Webhook URL *</span>
                      <input
                        type="url"
                        className="filter-input mono"
                        placeholder={SYNTHETIC_WEBHOOK_PLACEHOLDER}
                        value={draft.webhook_url}
                        onChange={(e) =>
                          setDraft((prev) => ({ ...prev, webhook_url: e.target.value }))
                        }
                        required
                      />
                    </label>
                  </div>

                  <div className="alert-form-footer">
                    <button type="submit" className="btn-primary btn-sm" disabled={saving}>
                      {saving
                        ? '保存中...'
                        : editingRuleId !== null
                          ? '保存修改'
                          : '创建告警规则'}
                    </button>
                  </div>
                </form>
              )}

              {/* 规则列表加载错误 / 空状态 / 表格 */}
              {rulesError && (
                <div className="admin-empty-box error" role="alert">
                  <span>{rulesError}</span>
                  <button
                    type="button"
                    className="btn-secondary btn-sm"
                    onClick={() => void refreshRules()}
                  >
                    重试
                  </button>
                </div>
              )}

              {!rulesError && rulesLoading && rules.length === 0 ? (
                <div className="alert-empty-state">正在加载告警规则...</div>
              ) : !rulesError && rules.length === 0 ? (
                <div className="alert-empty-state">
                  <p>暂无已配置的告警规则。</p>
                  {isAdmin && !formOpen && (
                    <button
                      type="button"
                      className="btn-primary btn-sm"
                      onClick={handleOpenCreateForm}
                    >
                      + 创建第一条告警规则
                    </button>
                  )}
                </div>
              ) : (
                <div className="alert-rules-list">
                  {rules.map((rule) => {
                    const typeMeta = getAlertRuleTypeMeta(rule.rule_type);
                    const isBusy = busyRuleId === rule.id;
                    const isTesting = testingRuleId === rule.id;
                    return (
                      <article
                        key={rule.id}
                        className={`alert-rule-card ${rule.enabled ? '' : 'is-disabled'}`}
                      >
                        <div className="alert-rule-top">
                          <div className="alert-rule-title-group">
                            <span className={`alert-type-badge tone-${typeMeta.tone}`}>
                              {typeMeta.label}
                            </span>
                            <h3 className="alert-rule-name">{rule.name}</h3>
                            <span
                              className={`status-pill ${rule.enabled ? 'status-enabled' : 'status-disabled'}`}
                            >
                              {rule.enabled ? '已启用' : '已停用'}
                            </span>
                          </div>

                          {isAdmin && (
                            <div className="alert-rule-actions">
                              <button
                                type="button"
                                className="btn-secondary btn-sm"
                                disabled={isBusy || isTesting}
                                onClick={() => void handleToggleRule(rule)}
                              >
                                {rule.enabled ? '停用' : '启用'}
                              </button>
                              <button
                                type="button"
                                className="btn-secondary btn-sm"
                                disabled={isBusy || isTesting}
                                onClick={() => void handleTestRule(rule)}
                              >
                                {isTesting ? '发送中...' : '测试发送'}
                              </button>
                              <button
                                type="button"
                                className="btn-secondary btn-sm"
                                disabled={isBusy || isTesting}
                                onClick={() => handleOpenEditForm(rule)}
                              >
                                编辑
                              </button>
                              <button
                                type="button"
                                className="btn-secondary btn-sm btn-danger-outline"
                                disabled={isBusy || isTesting}
                                onClick={() => void handleDeleteRule(rule)}
                              >
                                删除
                              </button>
                            </div>
                          )}
                        </div>

                        <div className="alert-rule-meta-grid">
                          <div className="alert-meta-item">
                            <span className="alert-meta-label">作用域</span>
                            <span className="alert-meta-value">
                              {formatAlertRuleScope(rule.service, rule.env)}
                            </span>
                          </div>
                          <div className="alert-meta-item">
                            <span className="alert-meta-label">触发条件</span>
                            <span className="alert-meta-value">
                              最近 {rule.window_minutes} 分钟 &gt;={' '}
                              <strong>{formatAlertMetricValue(rule.rule_type, rule.threshold)}</strong>
                            </span>
                          </div>
                          <div className="alert-meta-item">
                            <span className="alert-meta-label">静默期</span>
                            <span className="alert-meta-value">
                              {rule.cooldown_minutes > 0 ? `${rule.cooldown_minutes} 分钟` : '无静默'}
                            </span>
                          </div>
                          <div className="alert-meta-item">
                            <span className="alert-meta-label">最近触发</span>
                            <span className="alert-meta-value mono">
                              {formatAlertTimestamp(rule.last_triggered_at)}
                            </span>
                          </div>
                        </div>

                        {rule.rule_type === 'keyword' && rule.keyword && (
                          <div className="alert-rule-keyword-row">
                            <span className="alert-meta-label">关键词</span>
                            <code className="alert-keyword-chip">{rule.keyword}</code>
                          </div>
                        )}

                        <div className="alert-rule-webhook-row">
                          <span className="alert-meta-label">Webhook</span>
                          <span className="alert-webhook-url mono" title={rule.webhook_url}>
                            {rule.webhook_url}
                          </span>
                        </div>
                      </article>
                    );
                  })}
                </div>
              )}
            </>
          ) : (
            /* 告警历史页签 */
            <div className="alert-history-section">
              <div className="alert-history-toolbar">
                <div className="alert-history-filter-group">
                  <label className="dq-toolbar-label" htmlFor="alert-history-rule-filter">
                    按规则筛选
                  </label>
                  <select
                    id="alert-history-rule-filter"
                    className="filter-select"
                    value={historyRuleFilter}
                    onChange={(e) => {
                      setHistoryRuleFilter(e.target.value);
                      setHistoryPage(1);
                    }}
                  >
                    <option value="">全部告警规则</option>
                    {rules.map((r) => (
                      <option key={r.id} value={String(r.id)}>
                        #{r.id} {r.name}
                      </option>
                    ))}
                  </select>
                </div>
                <div className="alert-history-summary">共 {historyTotal} 条历史事件</div>
              </div>

              {historyError && (
                <div className="admin-empty-box error" role="alert">
                  <span>{historyError}</span>
                  <button
                    type="button"
                    className="btn-secondary btn-sm"
                    onClick={() => setHistoryRefreshTick((t) => t + 1)}
                  >
                    重试
                  </button>
                </div>
              )}

              {!historyError && historyLoading && historyItems.length === 0 ? (
                <div className="alert-empty-state">正在加载告警历史...</div>
              ) : !historyError && historyItems.length === 0 ? (
                <div className="alert-empty-state">暂无告警触发或测试发送历史记录。</div>
              ) : (
                <>
                  <div className="alert-history-table-wrap">
                    <table className="admin-table alert-history-table">
                      <thead>
                        <tr>
                          <th>触发时间</th>
                          <th>规则名称 / 类型</th>
                          <th>状态</th>
                          <th>指标 / 阈值</th>
                          <th>Webhook</th>
                          <th>摘要与错误详情</th>
                        </tr>
                      </thead>
                      <tbody>
                        {historyItems.map((ev) => {
                          const statusMeta = getAlertEventStatusMeta(ev.status);
                          const typeMeta = getAlertRuleTypeMeta(ev.rule_type);
                          return (
                            <tr key={ev.id}>
                              <td className="admin-time-cell mono">
                                {formatAlertTimestamp(ev.triggered_at)}
                              </td>
                              <td>
                                <div className="alert-history-rule-name">{ev.rule_name || `#${ev.rule_id}`}</div>
                                <span className={`alert-type-badge tone-${typeMeta.tone}`}>
                                  {typeMeta.label}
                                </span>
                              </td>
                              <td>
                                <span className={`alert-status-badge status-${statusMeta.tone}`}>
                                  {statusMeta.label}
                                </span>
                              </td>
                              <td className="mono">
                                <strong>{formatAlertMetricValue(ev.rule_type, ev.metric_value)}</strong>
                                <span className="alert-threshold-sep"> / </span>
                                <span>{formatAlertMetricValue(ev.rule_type, ev.threshold)}</span>
                              </td>
                              <td className="mono">
                                {ev.webhook_status_code > 0 ? `HTTP ${ev.webhook_status_code}` : '-'}
                              </td>
                              <td>
                                <div className="alert-history-summary-cell">{ev.summary}</div>
                                {ev.webhook_error && (
                                  <div className="alert-history-error-text">{ev.webhook_error}</div>
                                )}
                              </td>
                            </tr>
                          );
                        })}
                      </tbody>
                    </table>
                  </div>

                  {historyTotalPages > 1 && (
                    <div className="alert-pagination">
                      <button
                        type="button"
                        className="btn-secondary btn-sm"
                        disabled={historyPage <= 1 || historyLoading}
                        onClick={() => setHistoryPage((p) => Math.max(1, p - 1))}
                      >
                        上一页
                      </button>
                      <span className="alert-pagination-info">
                        第 {historyPage} / {historyTotalPages} 页
                      </span>
                      <button
                        type="button"
                        className="btn-secondary btn-sm"
                        disabled={historyPage >= historyTotalPages || historyLoading}
                        onClick={() => setHistoryPage((p) => p + 1)}
                      >
                        下一页
                      </button>
                    </div>
                  )}
                </>
              )}
            </div>
          )}
        </div>
      </aside>
    </div>
  );
}
