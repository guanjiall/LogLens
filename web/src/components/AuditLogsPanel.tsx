// 管理员专属审计日志查看面板：支持按操作人、操作类型与时间范围筛选、分页与倒序展示脱敏详情

import { useCallback, useEffect, useState, type FormEvent } from 'react';
import { isAbortError } from '../api/client.ts';
import type { AdminAuditLogItem, AuditLogFacets } from '../types/api.ts';
import { formatAdminTimestamp } from '../utils/admin.ts';
import {
  buildAuditLogsQuery,
  computeAuditPagination,
  createDefaultAuditLogFilter,
  formatAuditActionLabel,
  getAuditStatusTone,
  loadAdminAuditLogs,
  localDateTimeToISO,
  splitRedactedSegments,
  type AuditLogFilterState,
  type AuditTimePreset,
} from '../utils/auditLogs.ts';

interface AuditLogsPanelProps {
  open: boolean;
  active: boolean;
  onTotalChange?: (total: number) => void;
}

export function AuditLogsPanel({ open, active, onTotalChange }: AuditLogsPanelProps) {
  // 已生效查询条件与表单草稿状态
  const [appliedFilter, setAppliedFilter] = useState<AuditLogFilterState>(() =>
    createDefaultAuditLogFilter(),
  );
  const [draftActor, setDraftActor] = useState('');
  const [draftAction, setDraftAction] = useState('');
  const [draftTimePreset, setDraftTimePreset] = useState<AuditTimePreset>('all');
  const [draftStartLocal, setDraftStartLocal] = useState('');
  const [draftEndLocal, setDraftEndLocal] = useState('');
  const [formError, setFormError] = useState<string | null>(null);

  // 分页结果与分面候选列表
  const [items, setItems] = useState<AdminAuditLogItem[]>([]);
  const [total, setTotal] = useState(0);
  const [facets, setFacets] = useState<AuditLogFacets>({ actors: [], actions: [] });
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [forbidden, setForbidden] = useState(false);
  const [refreshTick, setRefreshTick] = useState(0);

  const fetchAuditPage = useCallback(
    async (filterState: AuditLogFilterState, signal?: AbortSignal) => {
      setLoading(true);
      setError(null);
      setForbidden(false);
      const query = buildAuditLogsQuery(filterState);
      const result = await loadAdminAuditLogs(query, undefined, signal);
      if (signal?.aborted) {
        return;
      }
      setLoading(false);
      if (result.ok) {
        setItems(result.data.items);
        setTotal(result.data.total);
        setFacets(result.data.facets);
        onTotalChange?.(result.data.total);
      } else {
        if (result.unauthorized) {
          // 401 已由全局未认证回调统一跳转登录页，此处不再冗余报错
          return;
        }
        setForbidden(Boolean(result.forbidden));
        setError(result.error);
      }
    },
    [onTotalChange],
  );

  // 抽屉打开且切入审计日志页签或筛选/分页变更时自动拉取最新记录
  useEffect(() => {
    if (!open || !active) {
      return;
    }
    const controller = new AbortController();
    fetchAuditPage(appliedFilter, controller.signal).catch((err: unknown) => {
      if (!isAbortError(err)) {
        setLoading(false);
        setError(err instanceof Error ? err.message : '加载审计日志失败');
      }
    });
    return () => controller.abort();
  }, [open, active, appliedFilter, refreshTick, fetchAuditPage]);

  // 提交筛选条件（重置回第 1 页）
  const handleFilterSubmit = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    setFormError(null);

    let startISO = '';
    let endISO = '';
    if (draftTimePreset === 'custom') {
      if (draftStartLocal) {
        startISO = localDateTimeToISO(draftStartLocal);
        if (!startISO) {
          setFormError('开始时间格式无效');
          return;
        }
      }
      if (draftEndLocal) {
        endISO = localDateTimeToISO(draftEndLocal);
        if (!endISO) {
          setFormError('结束时间格式无效');
          return;
        }
      }
      if (startISO && endISO && new Date(startISO).getTime() > new Date(endISO).getTime()) {
        setFormError('开始时间不能晚于结束时间');
        return;
      }
    }

    setAppliedFilter((prev) => ({
      ...prev,
      actor: draftActor.trim(),
      action: draftAction.trim(),
      timePreset: draftTimePreset,
      start: startISO,
      end: endISO,
      page: 1,
    }));
    setRefreshTick((t) => t + 1);
  };

  // 重置所有筛选条件
  const handleReset = () => {
    setFormError(null);
    setDraftActor('');
    setDraftAction('');
    setDraftTimePreset('all');
    setDraftStartLocal('');
    setDraftEndLocal('');
    setAppliedFilter(createDefaultAuditLogFilter());
    setRefreshTick((t) => t + 1);
  };

  const pagination = computeAuditPagination(total, appliedFilter.page, appliedFilter.pageSize);

  return (
    <div className="admin-section audit-logs-section">
      {/* 顶部摘要与刷新操作 */}
      <div className="admin-toolbar">
        <div className="admin-toolbar-meta">
          共 <strong>{total}</strong> 条审计记录（按时间倒序排列，密码、令牌与会话哈希均已自动脱敏）
        </div>
        <div className="admin-toolbar-actions">
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={() => setRefreshTick((t) => t + 1)}
            disabled={loading}
          >
            {loading ? '加载中...' : '刷新日志'}
          </button>
        </div>
      </div>

      {/* 筛选栏：操作人、操作类型与时间范围 */}
      <form className="audit-filter-bar" onSubmit={handleFilterSubmit} aria-label="审计日志筛选">
        <div className="audit-filter-row">
          <label className="audit-filter-field">
            <span>操作人</span>
            <select
              className="admin-input mono"
              value={draftActor}
              onChange={(e) => setDraftActor(e.target.value)}
              disabled={loading}
              aria-label="按操作人筛选"
            >
              <option value="">全部用户</option>
              {facets.actors.map((actorName) => (
                <option key={actorName} value={actorName}>
                  {actorName}
                </option>
              ))}
            </select>
          </label>

          <label className="audit-filter-field">
            <span>操作类型</span>
            <select
              className="admin-input"
              value={draftAction}
              onChange={(e) => setDraftAction(e.target.value)}
              disabled={loading}
              aria-label="按操作类型筛选"
            >
              <option value="">全部操作</option>
              {facets.actions.map((actionCode) => (
                <option key={actionCode} value={actionCode}>
                  {formatAuditActionLabel(actionCode)} ({actionCode})
                </option>
              ))}
            </select>
          </label>

          <label className="audit-filter-field">
            <span>时间范围</span>
            <select
              className="admin-input"
              value={draftTimePreset}
              onChange={(e) => setDraftTimePreset(e.target.value as AuditTimePreset)}
              disabled={loading}
              aria-label="按时间范围筛选"
            >
              <option value="all">全部时间</option>
              <option value="1h">最近 1 小时</option>
              <option value="24h">最近 24 小时</option>
              <option value="7d">最近 7 天</option>
              <option value="custom">自定义时间段</option>
            </select>
          </label>

          <div className="audit-filter-buttons">
            <button type="submit" className="btn btn-primary btn-sm" disabled={loading}>
              查询
            </button>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={handleReset}
              disabled={loading}
            >
              重置
            </button>
          </div>
        </div>

        {/* 自定义起止时间输入区 */}
        {draftTimePreset === 'custom' && (
          <div className="audit-custom-time-row">
            <label className="audit-filter-field">
              <span>开始时间</span>
              <input
                type="datetime-local"
                className="admin-input mono"
                value={draftStartLocal}
                onChange={(e) => setDraftStartLocal(e.target.value)}
                disabled={loading}
                aria-label="审计开始时间"
              />
            </label>
            <label className="audit-filter-field">
              <span>结束时间</span>
              <input
                type="datetime-local"
                className="admin-input mono"
                value={draftEndLocal}
                onChange={(e) => setDraftEndLocal(e.target.value)}
                disabled={loading}
                aria-label="审计结束时间"
              />
            </label>
          </div>
        )}

        {formError && (
          <div className="audit-form-error" role="alert">
            {formError}
          </div>
        )}
      </form>

      {/* 错误与无权限提示 */}
      {error ? (
        <div className="admin-empty-box error" role="alert">
          <span>
            {forbidden ? '当前账号不具备管理员权限，无法查看系统审计日志（HTTP 403）。' : error}
          </span>
          {!forbidden && (
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={() => setRefreshTick((t) => t + 1)}
            >
              重试
            </button>
          )}
        </div>
      ) : (
        <>
          {/* 审计日志倒序明细表 */}
          <div className="admin-table-card">
            <table className="admin-table admin-mgmt-table audit-logs-table">
              <thead>
                <tr>
                  <th className="audit-col-time">时间</th>
                  <th className="audit-col-actor">操作人</th>
                  <th className="audit-col-action">操作类型</th>
                  <th className="audit-col-target">目标资源 / 状态</th>
                  <th className="audit-col-details">脱敏详情</th>
                </tr>
              </thead>
              <tbody>
                {items.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="admin-table-empty">
                      {loading ? '正在加载审计日志...' : '当前筛选条件下暂无审计日志'}
                    </td>
                  </tr>
                ) : (
                  items.map((item) => {
                    const statusTone = getAuditStatusTone(item.status_code);
                    const detailText = item.details || item.filter_summary || '';
                    const detailSegments = splitRedactedSegments(detailText);
                    const roleClass =
                      item.actor_role === 'admin'
                        ? 'role-pill-admin'
                        : item.actor_role === 'viewer'
                          ? 'role-pill-viewer'
                          : 'role-pill-viewer';

                    return (
                      <tr key={item.id}>
                        <td className="mono admin-time-cell">
                          {formatAdminTimestamp(item.created_at)}
                        </td>
                        <td>
                          <div className="admin-user-cell">
                            <span className="mono admin-username-text">{item.actor}</span>
                            {item.actor_role && (
                              <span className={`role-pill ${roleClass}`}>{item.actor_role}</span>
                            )}
                          </div>
                        </td>
                        <td>
                          <div className="audit-action-cell">
                            <span className="audit-action-label">
                              {formatAuditActionLabel(item.action)}
                            </span>
                            <span className="audit-action-code mono">{item.action}</span>
                          </div>
                        </td>
                        <td>
                          <div className="audit-target-cell">
                            <span className="mono audit-resource-text" title={item.resource}>
                              {item.resource || '—'}
                            </span>
                            <div className="audit-status-meta">
                              <span className={`audit-status-pill tone-${statusTone} mono`}>
                                {item.status_code}
                              </span>
                              {item.error_code && (
                                <span className="audit-error-code mono">{item.error_code}</span>
                              )}
                              <span className="audit-duration-text mono">{item.duration_ms}ms</span>
                              {item.result_count > 0 && (
                                <span className="audit-count-text">{item.result_count} 条</span>
                              )}
                            </div>
                          </div>
                        </td>
                        <td className="audit-details-cell">
                          {detailSegments.length === 0 ? (
                            <span className="audit-details-empty">—</span>
                          ) : (
                            <div className="audit-details-text mono" title={detailText}>
                              {detailSegments.map((seg, idx) =>
                                seg.redacted ? (
                                  <span key={idx} className="audit-redacted-pill">
                                    {seg.text}
                                  </span>
                                ) : (
                                  <span key={idx}>{seg.text}</span>
                                ),
                              )}
                            </div>
                          )}
                        </td>
                      </tr>
                    );
                  })
                )}
              </tbody>
            </table>
          </div>

          {/* 底部分页控制栏 */}
          <div className="audit-pagination-bar">
            <div className="audit-pagination-info">
              {total === 0 ? (
                <span>共 0 条记录</span>
              ) : (
                <span>
                  显示第 <strong>{pagination.startIndex}</strong>–<strong>{pagination.endIndex}</strong>{' '}
                  条，共 <strong>{total}</strong> 条 · 第 <strong>{pagination.safePage}</strong> /{' '}
                  <strong>{pagination.totalPages}</strong> 页
                </span>
              )}
            </div>
            <div className="audit-pagination-controls">
              <label className="audit-page-size-select">
                <span>每页</span>
                <select
                  className="admin-input"
                  value={appliedFilter.pageSize}
                  disabled={loading}
                  aria-label="每页显示条数"
                  onChange={(e) => {
                    const nextSize = Number.parseInt(e.target.value, 10) || 20;
                    setAppliedFilter((prev) => ({
                      ...prev,
                      pageSize: nextSize,
                      page: 1,
                    }));
                  }}
                >
                  <option value={20}>20 条</option>
                  <option value={50}>50 条</option>
                  <option value={100}>100 条</option>
                </select>
              </label>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                disabled={loading || !pagination.canPrev}
                onClick={() =>
                  setAppliedFilter((prev) => ({ ...prev, page: Math.max(1, prev.page - 1) }))
                }
              >
                上一页
              </button>
              <button
                type="button"
                className="btn btn-secondary btn-sm"
                disabled={loading || !pagination.canNext}
                onClick={() =>
                  setAppliedFilter((prev) => ({ ...prev, page: prev.page + 1 }))
                }
              >
                下一页
              </button>
            </div>
          </div>
        </>
      )}
    </div>
  );
}
