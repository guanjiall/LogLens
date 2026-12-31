// 存储用量与保留策略只读抽屉组件：展示总存储占用、日志条数、保留策略、容量预警提示、按服务占比、按天趋势与只读机制说明
// 安全约束：本组件严格只读，绝不提供任何删除日志、清理存储或修改保留策略的按钮或写操作

import { useCallback, useEffect, useMemo, useState } from 'react';
import { isAbortError } from '../api/client.ts';
import type { StorageOverviewResponse, StorageWindow } from '../types/api.ts';
import {
  computeDayBarHeightPercent,
  formatBytes,
  formatSharePercent,
  formatStorageLogCount,
  formatStorageTime,
  getCapacityAlertMeta,
  getMaxDailyLogCount,
  getRetentionSourceLabel,
  getStorageSourceLabel,
  loadStorageOverview,
  STORAGE_WINDOWS,
} from '../utils/storage.ts';

interface StorageRetentionDrawerProps {
  open: boolean;
  onClose: () => void;
}

export function StorageRetentionDrawer({ open, onClose }: StorageRetentionDrawerProps) {
  const [windowRange, setWindowRange] = useState<StorageWindow>('14d');
  const [overview, setOverview] = useState<StorageOverviewResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [refreshTick, setRefreshTick] = useState(0);

  // 按 Escape 键关闭抽屉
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

  // 拉取存储用量与保留策略只读概览（401 由全局 unauthorizedHandler 自动跳转登录页）
  const fetchOverview = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      setError(null);
      try {
        const result = await loadStorageOverview(windowRange, undefined, signal);
        if (signal?.aborted) {
          return;
        }
        if (result.ok) {
          setOverview(result.data);
        } else if (!result.unauthorized) {
          setError(result.error);
        }
      } catch (err: unknown) {
        if (!isAbortError(err)) {
          setError(err instanceof Error ? err.message : '存储用量与保留策略数据加载失败');
        }
      } finally {
        if (!signal?.aborted) {
          setLoading(false);
        }
      }
    },
    [windowRange],
  );

  useEffect(() => {
    if (!open) {
      return;
    }
    const controller = new AbortController();
    void fetchOverview(controller.signal);
    return () => controller.abort();
  }, [open, fetchOverview, refreshTick]);

  const byService = overview?.by_service ?? [];
  const byDay = overview?.by_day ?? [];
  const maxDayCount = useMemo(() => getMaxDailyLogCount(byDay), [byDay]);

  if (!open) {
    return null;
  }

  const summary = overview?.summary;
  const capacityAlert = overview?.capacity_alert;
  const alertMeta = capacityAlert ? getCapacityAlertMeta(capacityAlert.level) : null;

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
        className="detail-drawer storage-retention-drawer"
        role="dialog"
        aria-modal="true"
        aria-label="存储用量与保留策略"
      >
        {/* 抽屉头部 */}
        <div className="drawer-header">
          <div className="drawer-header-main">
            <div className="storage-title-row">
              <h2 className="drawer-title">存储用量与保留策略</h2>
              <span className="storage-readonly-badge">严格只读</span>
            </div>
            <p className="drawer-subtitle">
              查看日志存储占用、按服务占比、按天趋势与 VictoriaLogs 保留周期策略（仅只读监控，不提供删除或清理操作）
            </p>
          </div>
          <div className="drawer-header-actions">
            <button
              type="button"
              className="btn-secondary btn-sm"
              onClick={() => setRefreshTick((t) => t + 1)}
              disabled={loading}
            >
              {loading ? '刷新中...' : '刷新'}
            </button>
            <button
              type="button"
              className="drawer-close-btn"
              onClick={onClose}
              aria-label="关闭存储用量与保留策略面板"
            >
              ✕
            </button>
          </div>
        </div>

        {/* 时间窗口切换工具栏 */}
        <div className="dq-toolbar storage-toolbar">
          <div className="dq-toolbar-group">
            <span className="dq-toolbar-label">统计窗口</span>
            <div className="preset-group" role="group" aria-label="存储统计时间窗口">
              {STORAGE_WINDOWS.map((item) => (
                <button
                  key={item.value}
                  type="button"
                  className={`preset-btn ${windowRange === item.value ? 'active' : ''}`}
                  onClick={() => setWindowRange(item.value)}
                >
                  {item.label}
                </button>
              ))}
            </div>
          </div>

          {overview && (
            <div className="dq-meta-info">
              <span>窗口 {overview.window}</span>
              <span className="storage-meta-sep">·</span>
              <span>耗时 {overview.took_ms} ms</span>
            </div>
          )}
        </div>

        {/* 主内容区 */}
        <div className="drawer-body storage-body">
          {/* 错误提示 */}
          {error && (
            <div className="state-banner error dq-state-banner" role="alert">
              <span>{error}</span>
              <button
                type="button"
                className="btn-secondary btn-sm"
                onClick={() => setRefreshTick((t) => t + 1)}
              >
                重试
              </button>
            </div>
          )}

          {/* 容量预警横幅（纯只读提示，绝无删除/清理/修改按钮） */}
          {capacityAlert && alertMeta && (
            <section
              className={`storage-alert-banner level-${alertMeta.tone}`}
              role={alertMeta.tone === 'warning' || alertMeta.tone === 'critical' ? 'alert' : 'status'}
              aria-label="存储容量预警提示"
            >
              <div className="storage-alert-header">
                <span className={`storage-alert-pill level-${alertMeta.tone}`}>{alertMeta.label}</span>
                <strong className="storage-alert-title">{capacityAlert.title}</strong>
                {typeof capacityAlert.usage_percent === 'number' && (
                  <span className="storage-alert-usage mono">
                    使用率 {capacityAlert.usage_percent.toFixed(1)}%
                  </span>
                )}
              </div>
              <p className="storage-alert-message">{capacityAlert.message}</p>
              {typeof capacityAlert.usage_percent === 'number' && capacityAlert.capacity_bytes > 0 && (
                <div className="storage-capacity-bar-wrap">
                  <div className="storage-capacity-track" aria-hidden="true">
                    <div
                      className={`storage-capacity-fill level-${alertMeta.tone}`}
                      style={{
                        width: `${Math.min(100, Math.max(0, capacityAlert.usage_percent))}%`,
                      }}
                    />
                  </div>
                  <div className="storage-capacity-scale mono">
                    <span>预警阈值 {formatBytes(capacityAlert.warn_bytes)}</span>
                    <span>容量上限 {formatBytes(capacityAlert.capacity_bytes)}</span>
                  </div>
                </div>
              )}
              <p className="storage-alert-guidance">{capacityAlert.guidance}</p>
            </section>
          )}

          {/* 汇总指标卡片 */}
          <section className="storage-summary-grid" aria-label="存储用量与保留策略汇总">
            <div className="dq-summary-card storage-summary-card">
              <div className="dq-summary-label">总存储占用</div>
              <div className="dq-summary-value">
                {summary ? formatBytes(summary.total_storage_bytes) : loading ? '...' : '0 B'}
              </div>
              <div className="dq-summary-sub">
                {summary
                  ? `${getStorageSourceLabel(summary.storage_source, summary.storage_measured)}${
                      typeof summary.free_disk_space_bytes === 'number'
                        ? ` · 磁盘可用 ${formatBytes(summary.free_disk_space_bytes)}`
                        : ''
                    }`
                  : '等待加载'}
              </div>
            </div>

            <div className="dq-summary-card storage-summary-card">
              <div className="dq-summary-label">窗口内日志总量</div>
              <div className="dq-summary-value">
                {summary ? formatStorageLogCount(summary.total_logs) : loading ? '...' : '0'}
              </div>
              <div className="dq-summary-sub">统计窗口 {windowRange} 内命中条数</div>
            </div>

            <div className="dq-summary-card storage-summary-card">
              <div className="dq-summary-label">当前保留策略</div>
              <div className="dq-summary-value storage-retention-value">
                {summary ? summary.retention_period : loading ? '...' : '-'}
              </div>
              <div className="dq-summary-sub">
                {summary ? `${getRetentionSourceLabel(summary.retention_source)} · 只读` : '等待加载'}
              </div>
            </div>

            <div className="dq-summary-card storage-summary-card">
              <div className="dq-summary-label">最早 / 最新日志时间</div>
              <div className="storage-time-bounds">
                <div className="storage-time-row">
                  <span className="storage-time-tag">最早</span>
                  <span className="storage-time-val mono">
                    {summary ? formatStorageTime(summary.earliest_log_time) : loading ? '...' : '暂无数据'}
                  </span>
                </div>
                <div className="storage-time-row">
                  <span className="storage-time-tag">最新</span>
                  <span className="storage-time-val mono">
                    {summary ? formatStorageTime(summary.latest_log_time) : loading ? '...' : '暂无数据'}
                  </span>
                </div>
              </div>
            </div>
          </section>

          {/* 首次加载中提示 */}
          {loading && !overview ? (
            <div className="dq-empty-state">正在加载存储用量统计、服务占比与按天日志趋势...</div>
          ) : (
            <>
              {/* 按服务占比视图 */}
              <section className="storage-section" aria-label="按服务日志占比">
                <div className="storage-section-header">
                  <h3 className="storage-section-title">按服务日志占比</h3>
                  <span className="storage-section-meta">
                    共 {byService.length} 个服务 · 按日志条数降序
                  </span>
                </div>
                {byService.length === 0 ? (
                  <div className="dq-empty-state storage-empty-compact">
                    当前时间窗口（{windowRange}）内暂无按服务统计的日志记录。
                  </div>
                ) : (
                  <div className="dq-table-wrap">
                    <table className="dq-table storage-table">
                      <thead>
                        <tr>
                          <th>服务名（service.name）</th>
                          <th className="num-col">日志条数</th>
                          <th>占比分布</th>
                          <th className="num-col">归因存储估算</th>
                        </tr>
                      </thead>
                      <tbody>
                        {byService.map((item) => (
                          <tr key={item.service_name}>
                            <td className="mono storage-service-name">{item.service_name}</td>
                            <td className="num-col mono">{formatStorageLogCount(item.log_count)}</td>
                            <td>
                              <div className="storage-share-cell">
                                <div className="storage-share-track" aria-hidden="true">
                                  <div
                                    className="storage-share-fill"
                                    style={{
                                      width: `${Math.min(100, Math.max(0, item.share_percent))}%`,
                                    }}
                                  />
                                </div>
                                <span className="storage-share-pct mono">
                                  {formatSharePercent(item.share_percent)}
                                </span>
                              </div>
                            </td>
                            <td className="num-col mono">{formatBytes(item.estimated_bytes)}</td>
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                )}
              </section>

              {/* 按天趋势视图 */}
              <section className="storage-section" aria-label="按天日志量趋势">
                <div className="storage-section-header">
                  <h3 className="storage-section-title">按天日志量趋势</h3>
                  <span className="storage-section-meta">
                    共 {byDay.length} 天有日志写入 · 按 UTC 日期升序
                  </span>
                </div>
                {byDay.length === 0 ? (
                  <div className="dq-empty-state storage-empty-compact">
                    当前时间窗口（{windowRange}）内暂无按天日志写入趋势数据。
                  </div>
                ) : (
                  <div className="storage-trend-card">
                    {/* 可视化柱状图 */}
                    <div className="storage-trend-chart" role="list" aria-label="每日日志量柱状图">
                      {byDay.map((day) => {
                        const heightPct = computeDayBarHeightPercent(day.log_count, maxDayCount);
                        return (
                          <div
                            key={day.date}
                            className="storage-trend-col"
                            role="listitem"
                            title={`${day.date}：${formatStorageLogCount(day.log_count)} 条（${formatSharePercent(day.share_percent)}）`}
                          >
                            <span className="storage-trend-count mono">
                              {formatStorageLogCount(day.log_count)}
                            </span>
                            <div className="storage-trend-bar-slot">
                              <div
                                className="storage-trend-bar"
                                style={{ height: `${heightPct}%` }}
                              />
                            </div>
                            <span className="storage-trend-date mono">{day.date.slice(5)}</span>
                          </div>
                        );
                      })}
                    </div>

                    {/* 每日明细表格 */}
                    <div className="dq-table-wrap storage-trend-table-wrap">
                      <table className="dq-table storage-table">
                        <thead>
                          <tr>
                            <th>日期（UTC）</th>
                            <th className="num-col">日志条数</th>
                            <th className="num-col">窗口占比</th>
                          </tr>
                        </thead>
                        <tbody>
                          {byDay.map((day) => (
                            <tr key={day.date}>
                              <td className="mono">{day.date}</td>
                              <td className="num-col mono">{formatStorageLogCount(day.log_count)}</td>
                              <td className="num-col mono">{formatSharePercent(day.share_percent)}</td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                    </div>
                  </div>
                )}
              </section>

              {/* 保留策略机制与只读说明区 */}
              <section className="storage-policy-box" aria-label="保留策略说明">
                <h3 className="storage-section-title">保留策略说明（只读）</h3>
                <ul className="storage-policy-list">
                  <li>
                    <strong>VictoriaLogs <code className="mono">-retentionPeriod</code> 自动过期机制：</strong>
                    VictoriaLogs 按时间分区存储日志，超出 <code className="mono">-retentionPeriod</code>（当前展示为{' '}
                    <code className="mono">{summary?.retention_period ?? '14d'}</code>）的旧分区会在后台自动回收释放磁盘空间，无需人工逐条删除。
                  </li>
                  <li>
                    <strong>导入历史日志前请先确认保留期：</strong>
                    向 VictoriaLogs 补录历史日志前，需提前在服务端将 <code className="mono">-retentionPeriod</code>{' '}
                    调整为覆盖目标历史时间跨度；否则早于保留期的历史日志在写入时会被自动丢弃。
                  </li>
                  <li>
                    <strong>严格只读视图：</strong>
                    {summary?.retention_read_only_note ||
                      '保留策略由 VictoriaLogs 服务端启动参数 -retentionPeriod 统一控制，LogLens 仅提供只读查看，不提供删除日志或修改保留期操作。'}
                  </li>
                </ul>
              </section>
            </>
          )}
        </div>
      </aside>
    </div>
  );
}
