// 采集健康与数据质量抽屉组件：展示按服务维度聚合的最近日志时间、日志量、ERROR 率与规范字段缺失率，并支持点击服务下钻检索

import { useCallback, useEffect, useMemo, useState } from 'react';
import { isAbortError } from '../api/client.ts';
import type {
  DataQualityPreset,
  DataQualityResponse,
  DataQualityServiceItem,
} from '../types/api.ts';
import {
  buildDataQualityRequest,
  DATA_QUALITY_PRESETS,
  formatDataQualityCount as formatCount,
  formatDataQualityRate,
  formatExactLogTime,
  formatHealthReason,
  formatRelativeLogTime,
  getHealthStatusMeta,
  getRateSeverityTone,
  loadDataQuality,
} from '../utils/dataQuality.ts';

interface IngestionHealthDrawerProps {
  open: boolean;
  initialEnv?: string;
  availableEnvs: string[];
  onClose: () => void;
  onDrilldownService: (item: DataQualityServiceItem, preset: DataQualityPreset) => void;
}

export function IngestionHealthDrawer({
  open,
  initialEnv = '',
  availableEnvs,
  onClose,
  onDrilldownService,
}: IngestionHealthDrawerProps) {
  const [preset, setPreset] = useState<DataQualityPreset>('24h');
  const [envFilter, setEnvFilter] = useState<string>(initialEnv);
  const [report, setReport] = useState<DataQualityResponse | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [refreshTick, setRefreshTick] = useState(0);

  // 打开抽屉时同步主页面当前选中的环境筛选
  useEffect(() => {
    if (open) {
      setEnvFilter(initialEnv);
    }
  }, [open, initialEnv]);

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

  // 拉取采集健康与数据质量报告
  const fetchReport = useCallback(
    async (signal?: AbortSignal) => {
      setLoading(true);
      setError(null);
      try {
        const result = await loadDataQuality(
          buildDataQualityRequest(preset, envFilter),
          undefined,
          signal,
        );
        if (signal?.aborted) {
          return;
        }
        if (result.ok) {
          setReport(result.data);
        } else if (!result.unauthorized) {
          setError(result.error);
        }
      } catch (err: unknown) {
        if (!isAbortError(err)) {
          setError(err instanceof Error ? err.message : '采集健康数据加载失败');
        }
      } finally {
        if (!signal?.aborted) {
          setLoading(false);
        }
      }
    },
    [preset, envFilter],
  );

  useEffect(() => {
    if (!open) {
      return;
    }
    const controller = new AbortController();
    void fetchReport(controller.signal);
    return () => controller.abort();
  }, [open, fetchReport, refreshTick]);

  // 合并主界面分面环境与当前报告中出现的环境，去重排序
  const envOptions = useMemo(() => {
    const set = new Set<string>();
    for (const env of availableEnvs) {
      if (env.trim()) set.add(env.trim());
    }
    if (envFilter.trim()) {
      set.add(envFilter.trim());
    }
    if (report) {
      for (const item of report.items) {
        const e = item['deployment.environment.name']?.trim();
        if (e) set.add(e);
      }
    }
    return Array.from(set).sort();
  }, [availableEnvs, envFilter, report]);

  if (!open) {
    return null;
  }

  const summary = report?.summary;
  const items = report?.items ?? [];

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
        className="detail-drawer ingestion-health-drawer"
        role="dialog"
        aria-modal="true"
        aria-label="采集健康与数据质量"
      >
        {/* 抽屉头部 */}
        <div className="drawer-header">
          <div className="drawer-header-main">
            <h2 className="drawer-title">采集健康与数据质量</h2>
            <p className="drawer-subtitle">
              按服务监控最近日志活跃度、ERROR 率及规范字段（app.controller / trace_id）完整度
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
              aria-label="关闭采集健康面板"
            >
              ✕
            </button>
          </div>
        </div>

        {/* 时间范围与环境筛选工具栏 */}
        <div className="dq-toolbar">
          <div className="dq-toolbar-group">
            <span className="dq-toolbar-label">时间范围</span>
            <div className="preset-group" role="group" aria-label="采集健康时间预设">
              {DATA_QUALITY_PRESETS.map((p) => (
                <button
                  key={p.value}
                  type="button"
                  className={`preset-btn ${preset === p.value ? 'active' : ''}`}
                  onClick={() => setPreset(p.value)}
                >
                  {p.label}
                </button>
              ))}
            </div>
          </div>

          <div className="dq-toolbar-group">
            <label className="dq-toolbar-label" htmlFor="dq-env-select">
              环境筛选
            </label>
            <select
              id="dq-env-select"
              className="filter-select dq-env-select"
              value={envFilter}
              onChange={(e) => setEnvFilter(e.target.value)}
            >
              <option value="">全部环境</option>
              {envOptions.map((env) => (
                <option key={env} value={env}>
                  {env}
                </option>
              ))}
            </select>
          </div>

          {report && (
            <div className="dq-meta-info">
              <span>耗时 {report.took_ms} ms</span>
            </div>
          )}
        </div>

        {/* 主内容区 */}
        <div className="drawer-body dq-body">
          {/* 全局汇总指标卡片 */}
          <section className="dq-summary-grid" aria-label="采集健康全局汇总">
            <div className="dq-summary-card">
              <div className="dq-summary-label">活跃服务数</div>
              <div className="dq-summary-value">
                {summary ? formatCount(summary.active_services) : loading ? '...' : '0'}
              </div>
              {summary && (
                <div className="dq-summary-breakdown">
                  <span className="dq-pill tone-healthy">正常 {summary.healthy_services}</span>
                  <span className="dq-pill tone-warning">告警 {summary.warning_services}</span>
                  <span className="dq-pill tone-stale">静默 {summary.stale_services}</span>
                </div>
              )}
            </div>

            <div className="dq-summary-card">
              <div className="dq-summary-label">日志总量</div>
              <div className="dq-summary-value">
                {summary ? formatCount(summary.total_logs) : loading ? '...' : '0'}
              </div>
              <div className="dq-summary-sub">时间窗 {preset} 内匹配日志</div>
            </div>

            <div className="dq-summary-card">
              <div className="dq-summary-label">整体 ERROR 率</div>
              <div
                className={`dq-summary-value tone-${summary ? getRateSeverityTone(summary.error_rate, 0.05) : 'ok'}`}
              >
                {summary ? formatDataQualityRate(summary.error_rate) : loading ? '...' : '0.0%'}
              </div>
              <div className="dq-summary-sub">
                ERROR / FATAL {summary ? formatCount(summary.error_logs) : '0'} 条
              </div>
            </div>

            <div className="dq-summary-card">
              <div className="dq-summary-label">
                <code className="mono">app.controller</code> 缺失率
              </div>
              <div
                className={`dq-summary-value tone-${summary ? getRateSeverityTone(summary.missing_controller_rate, 0.2) : 'ok'}`}
              >
                {summary
                  ? formatDataQualityRate(summary.missing_controller_rate)
                  : loading
                    ? '...'
                    : '0.0%'}
              </div>
              <div className="dq-summary-sub">
                缺失 {summary ? formatCount(summary.missing_controller_count) : '0'} 条
              </div>
            </div>

            <div className="dq-summary-card">
              <div className="dq-summary-label">
                <code className="mono">trace_id</code> 缺失率
              </div>
              <div
                className={`dq-summary-value tone-${summary ? getRateSeverityTone(summary.missing_trace_id_rate, 0.2) : 'ok'}`}
              >
                {summary
                  ? formatDataQualityRate(summary.missing_trace_id_rate)
                  : loading
                    ? '...'
                    : '0.0%'}
              </div>
              <div className="dq-summary-sub">
                缺失 {summary ? formatCount(summary.missing_trace_id_count) : '0'} 条
              </div>
            </div>
          </section>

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

          {/* 加载中、空状态或按服务数据质量表格 */}
          {loading && !report ? (
            <div className="dq-empty-state">正在加载各服务采集健康与数据质量指标...</div>
          ) : !error && items.length === 0 ? (
            <div className="dq-empty-state">
              当前时间范围（{preset}）{envFilter ? `与环境（${envFilter}）` : ''}
              内暂无服务日志上报记录。
            </div>
          ) : (
            <div className="dq-table-wrap">
              <table className="dq-table">
                <thead>
                  <tr>
                    <th>服务 / 环境</th>
                    <th>健康状态</th>
                    <th>最近日志时间</th>
                    <th className="num-col">日志量</th>
                    <th className="num-col">ERROR 数 / 率</th>
                    <th>app.controller 缺失率</th>
                    <th>trace_id 缺失率</th>
                    <th className="action-col">下钻</th>
                  </tr>
                </thead>
                <tbody>
                  {items.map((item) => {
                    const serviceName = item['service.name'];
                    const envName = item['deployment.environment.name'] || '';
                    const rowKey = `${serviceName || '__unknown__'}::${envName}`;
                    const statusMeta = getHealthStatusMeta(item.health_status);
                    const reasonsTitle =
                      item.health_reasons.length > 0
                        ? item.health_reasons.map(formatHealthReason).join('；')
                        : '各项采集与字段指标均正常';
                    const isStale = item.health_status === 'stale';
                    const errTone = getRateSeverityTone(item.error_rate, 0.05);
                    const ctrlTone = getRateSeverityTone(item.missing_controller_rate, 0.2);
                    const traceTone = getRateSeverityTone(item.missing_trace_id_rate, 0.2);
                    const canDrilldown = Boolean(serviceName);

                    return (
                      <tr
                        key={rowKey}
                        className={`dq-row ${canDrilldown ? 'clickable' : ''} ${isStale ? 'row-stale' : ''}`}
                        onClick={() => {
                          if (canDrilldown) {
                            onDrilldownService(item, preset);
                          }
                        }}
                      >
                        <td>
                          <div className="dq-service-cell">
                            <span className="dq-service-name mono">
                              {serviceName || '(未标记服务)'}
                            </span>
                            {envName && <span className="dq-env-tag mono">{envName}</span>}
                          </div>
                        </td>
                        <td>
                          <span
                            className={`dq-status-badge status-${statusMeta.tone}`}
                            title={reasonsTitle}
                          >
                            <span className="dq-status-dot" aria-hidden="true" />
                            <span>{statusMeta.label}</span>
                          </span>
                          {item.health_reasons.length > 0 && (
                            <div className="dq-reason-hint" title={reasonsTitle}>
                              {formatHealthReason(item.health_reasons[0])}
                            </div>
                          )}
                        </td>
                        <td>
                          <div className={`dq-time-relative ${isStale ? 'is-stale' : ''}`}>
                            {formatRelativeLogTime(item.last_log_time, item.seconds_since_last_log)}
                          </div>
                          <div className="dq-time-exact mono">
                            {formatExactLogTime(item.last_log_time)}
                          </div>
                        </td>
                        <td className="num-col mono">{formatCount(item.total_logs)}</td>
                        <td className="num-col">
                          <div className="dq-error-cell">
                            <span className="mono">{formatCount(item.error_logs)}</span>
                            <span className={`dq-rate-chip tone-${errTone}`}>
                              {formatDataQualityRate(item.error_rate)}
                            </span>
                          </div>
                        </td>
                        <td>
                          <div className="dq-missing-cell">
                            <div className="dq-missing-top">
                              <span className={`dq-rate-text tone-${ctrlTone}`}>
                                {formatDataQualityRate(item.missing_controller_rate)}
                              </span>
                              <span className="dq-missing-count mono">
                                {formatCount(item.missing_controller_count)} 条
                              </span>
                            </div>
                            <div className="dq-progress-track" aria-hidden="true">
                              <div
                                className={`dq-progress-fill tone-${ctrlTone}`}
                                style={{
                                  width: `${Math.min(100, Math.max(0, item.missing_controller_rate * 100))}%`,
                                }}
                              />
                            </div>
                          </div>
                        </td>
                        <td>
                          <div className="dq-missing-cell">
                            <div className="dq-missing-top">
                              <span className={`dq-rate-text tone-${traceTone}`}>
                                {formatDataQualityRate(item.missing_trace_id_rate)}
                              </span>
                              <span className="dq-missing-count mono">
                                {formatCount(item.missing_trace_id_count)} 条
                              </span>
                            </div>
                            <div className="dq-progress-track" aria-hidden="true">
                              <div
                                className={`dq-progress-fill tone-${traceTone}`}
                                style={{
                                  width: `${Math.min(100, Math.max(0, item.missing_trace_id_rate * 100))}%`,
                                }}
                              />
                            </div>
                          </div>
                        </td>
                        <td className="action-col">
                          <button
                            type="button"
                            className="btn-link dq-drilldown-btn"
                            disabled={!canDrilldown}
                            onClick={(event) => {
                              event.stopPropagation();
                              if (canDrilldown) {
                                onDrilldownService(item, preset);
                              }
                            }}
                          >
                            查看日志 →
                          </button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>
      </aside>
    </div>
  );
}
