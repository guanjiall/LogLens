// Trace 瀑布图与链路完整性提示面板（嵌入于日志详情抽屉「链路日志」标签页）

import { useMemo } from 'react';
import type { LogItem, TraceWaterfallResponse } from '../types/api.ts';
import {
  formatControllerMethod,
  formatLogTimestamp,
  getSeverityVariant,
  getStatusVariant,
} from '../utils/filters.ts';
import { isSameLogRecord } from '../utils/logDetail.ts';
import {
  buildTimeAxisTicks,
  computeWaterfallBarMetrics,
  formatTraceDuration,
  getCompletenessDisplay,
  isWaterfallNodeError,
} from '../utils/traceWaterfall.ts';

export type TraceViewMode = 'waterfall' | 'list';

interface TraceWaterfallPanelProps {
  traceId: string;
  currentItem: LogItem;
  data: TraceWaterfallResponse | null;
  loading: boolean;
  error: string | null;
  viewMode: TraceViewMode;
  copiedTraceId: boolean;
  onCopyTraceId: () => void;
  onViewModeChange: (mode: TraceViewMode) => void;
  onRefresh: () => void;
  onSelectLog: (item: LogItem) => void;
}

export function TraceWaterfallPanel({
  traceId,
  currentItem,
  data,
  loading,
  error,
  viewMode,
  copiedTraceId,
  onCopyTraceId,
  onViewModeChange,
  onRefresh,
  onSelectLog,
}: TraceWaterfallPanelProps) {
  const completenessDisplay = useMemo(
    () => (data ? getCompletenessDisplay(data.completeness) : null),
    [data],
  );

  const axisTicks = useMemo(
    () => buildTimeAxisTicks(data?.summary.total_duration_ms ?? 0),
    [data?.summary.total_duration_ms],
  );

  if (!traceId) {
    return (
      <div className="drawer-empty-state">
        <div className="empty-state-title">当前日志缺少 trace_id</div>
        <div className="empty-state-desc">
          该条日志未携带 <code className="mono">trace_id</code>，无法生成 Trace 瀑布图或分析链路完整性。
        </div>
      </div>
    );
  }

  return (
    <div className="trace-tab-content">
      {/* 顶部工具栏：Trace ID、视图切换（瀑布图 / 列表）与刷新按钮 */}
      <div className="trace-toolbar">
        <div className="trace-toolbar-left">
          <span className="trace-toolbar-label">Trace ID</span>
          <code className="mono trace-toolbar-id" title={traceId}>
            {traceId}
          </code>
          <button
            type="button"
            className={`mini-copy-btn ${copiedTraceId ? 'copied' : ''}`}
            onClick={onCopyTraceId}
          >
            {copiedTraceId ? '已复制' : '复制'}
          </button>
        </div>

        <div className="trace-toolbar-right">
          <div className="sort-tabs" role="group" aria-label="链路视图切换">
            <button
              type="button"
              className={`sort-tab ${viewMode === 'waterfall' ? 'active' : ''}`}
              onClick={() => onViewModeChange('waterfall')}
            >
              瀑布图
            </button>
            <button
              type="button"
              className={`sort-tab ${viewMode === 'list' ? 'active' : ''}`}
              onClick={() => onViewModeChange('list')}
            >
              时间轴列表
            </button>
          </div>
          <button
            type="button"
            className="btn btn-secondary btn-xs"
            disabled={loading}
            onClick={onRefresh}
          >
            {loading ? '刷新中...' : '刷新链路'}
          </button>
        </div>
      </div>

      {/* 加载中 / 错误 / 空状态 */}
      {error ? (
        <div className="inline-state inline-error">
          <span>Trace 瀑布图加载失败：{error}</span>
          <button type="button" className="btn btn-secondary btn-xs" onClick={onRefresh}>
            重试
          </button>
        </div>
      ) : loading && !data ? (
        <div className="inline-state">正在加载 Trace 瀑布图与链路完整性分析...</div>
      ) : !data || data.nodes.length === 0 ? (
        <div className="drawer-empty-state">
          <div className="empty-state-title">未查询到该 Trace 的链路日志</div>
          <div className="empty-state-desc">
            未检索到与 <code className="mono">{traceId}</code> 关联的 Span 或日志记录。
          </div>
        </div>
      ) : (
        <>
          {/* Trace 汇总指标条：总耗时、节点数、涉及服务数、ERROR 节点数 */}
          <div className="trace-summary-grid" aria-label="Trace 汇总统计">
            <div className="trace-stat-card">
              <span className="trace-stat-label">链路总耗时</span>
              <span className="trace-stat-value mono">
                {formatTraceDuration(data.summary.total_duration_ms)}
              </span>
            </div>
            <div className="trace-stat-card">
              <span className="trace-stat-label">Span / 日志数</span>
              <span className="trace-stat-value mono">{data.summary.total_nodes}</span>
            </div>
            <div className="trace-stat-card">
              <span className="trace-stat-label">涉及服务</span>
              <span className="trace-stat-value mono">{data.summary.service_count}</span>
            </div>
            <div
              className={`trace-stat-card ${data.summary.error_count > 0 ? 'trace-stat-error' : ''}`}
            >
              <span className="trace-stat-label">ERROR 节点</span>
              <span className="trace-stat-value mono">{data.summary.error_count}</span>
            </div>
          </div>

          {/* 链路完整性提示横幅（链路完整 / 无入口 / 无出口 / 断链） */}
          {completenessDisplay && (
            <section
              className={`trace-completeness-banner status-${completenessDisplay.variant}`}
              aria-label="链路完整性提示"
            >
              <div className="trace-completeness-head">
                <span className={`trace-completeness-badge badge-${completenessDisplay.variant}`}>
                  {completenessDisplay.badgeText}
                </span>
                <span className="trace-completeness-summary">{completenessDisplay.title}</span>
              </div>

              {completenessDisplay.hints.length > 0 && (
                <ul className="trace-completeness-hints">
                  {completenessDisplay.hints.map((hint, idx) => (
                    <li key={`${hint.code}-${idx}`} className="trace-completeness-hint-item">
                      <span className={`trace-hint-tag severity-${hint.severity}`}>
                        {hint.label}
                      </span>
                      <span className="trace-hint-msg">{hint.message}</span>
                    </li>
                  ))}
                </ul>
              )}
            </section>
          )}

          {/* 视图模式 1：Trace 瀑布图 */}
          {viewMode === 'waterfall' ? (
            <div className="waterfall-container" role="list" aria-label="Trace 瀑布图时间轴">
              {/* 顶部列头与时间刻度标尺 */}
              <div className="waterfall-header">
                <div className="waterfall-col-info">服务 / 控制器方法</div>
                <div className="waterfall-col-meta">状态 / 耗时</div>
                <div className="waterfall-col-track" aria-hidden="true">
                  <div className="waterfall-axis">
                    {axisTicks.map((tick) => (
                      <span
                        key={tick.pct}
                        className="waterfall-axis-tick mono"
                        style={{ left: `${tick.pct}%` }}
                      >
                        {tick.label}
                      </span>
                    ))}
                  </div>
                </div>
              </div>

              {/* 瀑布图节点行 */}
              <div className="waterfall-rows">
                {data.nodes.map((node, idx) => {
                  const isCurrent = isSameLogRecord(node.log, currentItem);
                  const isErr = isWaterfallNodeError(node);
                  const sevVariant = getSeverityVariant(node.severity_text);
                  const statusVariant = getStatusVariant(node['http.response.status_code']);
                  const handler = formatControllerMethod(
                    node['app.controller'],
                    node['app.handler_method'],
                  );
                  const displayTarget =
                    handler !== '-'
                      ? handler
                      : node['http.route'] || node._msg || '未命名节点';
                  const bar = computeWaterfallBarMetrics(
                    node.offset_ms,
                    node.duration_ms,
                    data.summary.total_duration_ms,
                  );
                  const indentPx = Math.min(node.depth, 4) * 14;

                  return (
                    <button
                      key={`${node._time}-${node.span_id || ''}-${idx}`}
                      type="button"
                      role="listitem"
                      className={`waterfall-row ${isErr ? 'is-error' : ''} ${
                        isCurrent ? 'is-current' : ''
                      }`}
                      onClick={() => onSelectLog(node.log)}
                      title={`点击查看详情 | ${node['service.name'] || '-'} ${displayTarget} | 偏移 ${bar.offsetLabel} | 耗时 ${bar.durationLabel}`}
                    >
                      {/* 左侧：层级缩进、服务名、控制器方法与根/当前标签 */}
                      <div className="waterfall-col-info">
                        <div
                          className="waterfall-node-indent"
                          style={{ paddingLeft: `${indentPx}px` }}
                        >
                          {node.depth > 0 && (
                            <span className="waterfall-branch-glyph" aria-hidden="true">
                              └
                            </span>
                          )}
                          <div className="waterfall-node-labels">
                            <div className="waterfall-node-top">
                              <span
                                className={`service-badge ${isErr ? 'service-badge-error' : ''}`}
                              >
                                {node['service.name'] || 'unknown-service'}
                              </span>
                              {node.is_root && <span className="waterfall-root-tag">入口</span>}
                              {isCurrent && <span className="trace-current-tag">当前</span>}
                            </div>
                            <div className="waterfall-node-handler mono" title={displayTarget}>
                              {displayTarget}
                            </div>
                          </div>
                        </div>
                      </div>

                      {/* 中间：日志级别 / HTTP 状态码 / 节点耗时 */}
                      <div className="waterfall-col-meta mono">
                        <div className="waterfall-meta-badges">
                          <span className={`level-badge level-${sevVariant}`}>
                            {node.severity_text || 'INFO'}
                          </span>
                          {typeof node['http.response.status_code'] === 'number' && (
                            <span className={`status-code status-${statusVariant}`}>
                              {node['http.response.status_code']}
                            </span>
                          )}
                        </div>
                        <span className="waterfall-meta-duration">
                          {typeof node.duration_ms === 'number'
                            ? formatTraceDuration(node.duration_ms)
                            : '无耗时'}
                        </span>
                      </div>

                      {/* 右侧：按比例定位的时间轴轨道与进度条 */}
                      <div className="waterfall-col-track">
                        <div className="waterfall-track-grid" aria-hidden="true">
                          <span className="waterfall-grid-line" style={{ left: '25%' }} />
                          <span className="waterfall-grid-line" style={{ left: '50%' }} />
                          <span className="waterfall-grid-line" style={{ left: '75%' }} />
                        </div>
                        <div
                          className={`waterfall-bar bar-${isErr ? 'error' : sevVariant} ${
                            bar.isInstant ? 'bar-instant' : ''
                          }`}
                          style={{
                            left: `${bar.leftPct}%`,
                            width: `${bar.widthPct}%`,
                          }}
                        />
                        <span className="waterfall-bar-caption mono">
                          {bar.offsetLabel} · {bar.durationLabel}
                        </span>
                      </div>
                    </button>
                  );
                })}
              </div>
            </div>
          ) : (
            /* 视图模式 2：经典时间轴列表（点击节点同样可切换当前日志详情） */
            <div className="trace-timeline" role="list" aria-label="同链路时间轴日志">
              {data.nodes.map((node, idx) => {
                const traceLog = node.log;
                const isCurrent = isSameLogRecord(traceLog, currentItem);
                const isErr = isWaterfallNodeError(node);
                const tSev = getSeverityVariant(node.severity_text);
                const tStatus = getStatusVariant(node['http.response.status_code']);
                const handler = formatControllerMethod(
                  node['app.controller'],
                  node['app.handler_method'],
                );
                return (
                  <button
                    key={`${node._time}-${node.span_id || ''}-${idx}`}
                    type="button"
                    role="listitem"
                    className={`trace-timeline-item ${isCurrent ? 'is-current' : ''} ${
                      isErr ? 'is-error' : ''
                    }`}
                    onClick={() => onSelectLog(traceLog)}
                  >
                    <div className="trace-step-rail" aria-hidden="true">
                      <span className={`trace-node-dot dot-${isErr ? 'error' : tSev}`} />
                      {idx < data.nodes.length - 1 && <span className="trace-node-line" />}
                    </div>
                    <div className="trace-item-body">
                      <div className="trace-item-top">
                        <span className="mono trace-item-time">
                          {formatLogTimestamp(node._time)} (+{node.offset_ms}ms)
                        </span>
                        <span className={`level-badge level-${tSev}`}>
                          {node.severity_text || 'INFO'}
                        </span>
                        <span className="service-badge">{node['service.name'] || '-'}</span>
                        <span className="mono trace-item-handler" title={handler}>
                          {handler}
                        </span>
                        {isCurrent && <span className="trace-current-tag">当前日志</span>}
                        <span className="trace-item-metrics mono">
                          {typeof node['http.response.status_code'] === 'number' && (
                            <span className={`status-code status-${tStatus}`}>
                              {node['http.response.status_code']}
                            </span>
                          )}
                          {typeof node.duration_ms === 'number' && (
                            <span className="trace-duration">{node.duration_ms} ms</span>
                          )}
                        </span>
                      </div>
                      <div className="trace-item-route mono">
                        {node['http.request.method'] && (
                          <span className="http-method-tag">{node['http.request.method']}</span>
                        )}
                        <span>{node['http.route'] || '-'}</span>
                      </div>
                      <div className="trace-item-msg">{node._msg || '-'}</div>
                    </div>
                  </button>
                );
              })}
            </div>
          )}
        </>
      )}
    </div>
  );
}
