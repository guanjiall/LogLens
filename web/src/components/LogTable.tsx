// 高密度日志列表组件（POST /api/search），支持加载更多分页、日志导出（JSON/CSV）、复制安全 LogsQL 与行选中

import type { ExportFormat, LogItem } from '../types/api.ts';
import {
  formatControllerMethod,
  formatLogTimestamp,
  getSeverityVariant,
  getStatusVariant,
} from '../utils/filters.ts';

export interface LogActionFeedback {
  level: 'success' | 'warning' | 'error';
  message: string;
}

interface LogTableProps {
  items: LogItem[];
  total: number;
  hasMore: boolean;
  tookMs: number | null;
  loading: boolean;
  loadingMore: boolean;
  error: string | null;
  selectedIndex: number | null;
  exportingFormat: ExportFormat | null;
  copyingLogsQL: boolean;
  actionFeedback: LogActionFeedback | null;
  onSelectRow: (index: number) => void;
  onLoadMore: () => void;
  onRetry: () => void;
  onExportLogs: (format: ExportFormat) => void;
  onCopyLogsQL: () => void;
  onDismissFeedback: () => void;
}

export function LogTable({
  items,
  total,
  hasMore,
  tookMs,
  loading,
  loadingMore,
  error,
  selectedIndex,
  exportingFormat,
  copyingLogsQL,
  actionFeedback,
  onSelectRow,
  onLoadMore,
  onRetry,
  onExportLogs,
  onCopyLogsQL,
  onDismissFeedback,
}: LogTableProps) {
  const exportBusy = exportingFormat !== null;

  return (
    <section className="panel-card log-table-panel" aria-label="日志明细列表">
      <div className="panel-header log-table-header">
        <div className="panel-title-group">
          <h2 className="panel-title">日志明细</h2>
          <span className="panel-count-pill">
            已加载 {items.length.toLocaleString()} / 共 {total.toLocaleString()} 条
          </span>
          {tookMs !== null && <span className="panel-meta">耗时 {tookMs} ms</span>}
        </div>
        <div className="log-table-header-right">
          <div className="panel-hint">点击日志行打开右侧详情抽屉</div>
          <div className="log-export-actions" role="toolbar" aria-label="日志导出与 LogsQL 操作">
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              disabled={copyingLogsQL}
              onClick={onCopyLogsQL}
              title="复制由后端安全生成的当前筛选条件 LogsQL 查询语句"
            >
              {copyingLogsQL ? '复制中...' : '复制 LogsQL'}
            </button>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              disabled={exportBusy}
              onClick={() => onExportLogs('json')}
              title="导出当前筛选条件对应的脱敏 JSON 日志文件"
            >
              {exportingFormat === 'json' ? '导出中...' : '导出 JSON'}
            </button>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              disabled={exportBusy}
              onClick={() => onExportLogs('csv')}
              title="导出当前筛选条件对应的脱敏 CSV 日志文件（含公式注入防护）"
            >
              {exportingFormat === 'csv' ? '导出中...' : '导出 CSV'}
            </button>
          </div>
        </div>
      </div>

      {actionFeedback && (
        <div
          className={`log-action-feedback log-action-feedback-${actionFeedback.level}`}
          role={actionFeedback.level === 'error' ? 'alert' : 'status'}
        >
          <span>{actionFeedback.message}</span>
          <button
            type="button"
            className="log-action-feedback-close"
            aria-label="关闭提示"
            onClick={onDismissFeedback}
          >
            ×
          </button>
        </div>
      )}

      {error ? (
        <div className="inline-state inline-error">
          <span>日志查询失败：{error}</span>
          <button type="button" className="btn btn-secondary btn-sm" onClick={onRetry}>
            重试
          </button>
        </div>
      ) : loading && items.length === 0 ? (
        <div className="inline-state">正在检索日志...</div>
      ) : items.length === 0 ? (
        <div className="inline-state">
          当前筛选条件下未命中日志，请尝试放宽时间范围、级别或关键词条件。
        </div>
      ) : (
        <>
          <div className="log-table-wrap">
            <table className="admin-table log-table">
              <thead>
                <tr>
                  <th className="col-time">时间</th>
                  <th className="col-level">级别</th>
                  <th className="col-service">服务</th>
                  <th className="col-handler">Controller.method</th>
                  <th className="col-route">路由</th>
                  <th className="col-msg">日志消息</th>
                  <th className="col-status">状态码</th>
                  <th className="col-duration">耗时</th>
                  <th className="col-trace">trace_id</th>
                </tr>
              </thead>
              <tbody>
                {items.map((item, idx) => {
                  const sevVariant = getSeverityVariant(item.severity_text);
                  const statusVariant = getStatusVariant(item['http.response.status_code']);
                  const isSelected = selectedIndex === idx;
                  const handlerText = formatControllerMethod(
                    item['app.controller'],
                    item['app.handler_method'],
                  );

                  return (
                    <tr
                      key={`${item._time}-${item.trace_id || ''}-${item.span_id || ''}-${idx}`}
                      className={`clickable-row ${isSelected ? 'row-selected' : ''} ${
                        sevVariant === 'error' ? 'row-error-tint' : ''
                      }`}
                      onClick={() => onSelectRow(idx)}
                    >
                      <td className="col-time mono" title={item._time}>
                        {formatLogTimestamp(item._time)}
                      </td>
                      <td className="col-level">
                        <span className={`level-badge level-${sevVariant}`}>
                          {item.severity_text || 'INFO'}
                        </span>
                      </td>
                      <td className="col-service">
                        <span className="service-badge" title={item['service.name'] || ''}>
                          {item['service.name'] || '-'}
                        </span>
                      </td>
                      <td
                        className="col-handler mono"
                        title={item['app.controller_class'] || handlerText}
                      >
                        <div className="truncate-cell">{handlerText}</div>
                      </td>
                      <td
                        className="col-route mono"
                        title={`${item['http.request.method'] || ''} ${item['http.route'] || ''}`.trim()}
                      >
                        <div className="route-cell">
                          {item['http.request.method'] && (
                            <span className="http-method-tag">{item['http.request.method']}</span>
                          )}
                          <span className="truncate-cell">{item['http.route'] || '-'}</span>
                        </div>
                      </td>
                      <td className="col-msg" title={item._msg}>
                        <div className="msg-truncate">{item._msg || '-'}</div>
                      </td>
                      <td className="col-status mono">
                        {typeof item['http.response.status_code'] === 'number' ? (
                          <span className={`status-code status-${statusVariant}`}>
                            {item['http.response.status_code']}
                          </span>
                        ) : (
                          <span className="muted">-</span>
                        )}
                      </td>
                      <td className="col-duration mono">
                        {typeof item.duration_ms === 'number' ? (
                          `${item.duration_ms} ms`
                        ) : (
                          <span className="muted">-</span>
                        )}
                      </td>
                      <td className="col-trace mono">
                        {item.trace_id ? (
                          <span className="trace-badge" title={item.trace_id}>
                            {item.trace_id.length > 12
                              ? `${item.trace_id.slice(0, 12)}…`
                              : item.trace_id}
                          </span>
                        ) : (
                          <span className="muted">-</span>
                        )}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>

          <div className="log-table-footer">
            <span className="footer-summary">
              当前显示 1 - {items.length.toLocaleString()} 条，共 {total.toLocaleString()} 条匹配日志
            </span>
            <div className="footer-actions">
              {hasMore ? (
                <button
                  type="button"
                  className="btn btn-secondary"
                  disabled={loadingMore}
                  onClick={onLoadMore}
                >
                  {loadingMore ? '加载中...' : '加载更多'}
                </button>
              ) : (
                <span className="footer-end-hint">已展示全部匹配记录</span>
              )}
            </div>
          </div>
        </>
      )}
    </section>
  );
}
