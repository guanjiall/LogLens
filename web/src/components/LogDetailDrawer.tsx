// 完整右侧日志详情抽屉（Phase 1 PR 5）：
// 包含错误定位与请求上下文头部，以及“请求/响应”、“异常堆栈”、“链路日志”、“全部字段”四个标签页

import { useEffect, useMemo, useState } from 'react';
import { fetchLogs, isAbortError } from '../api/client.ts';
import type { LogItem } from '../types/api.ts';
import {
  formatControllerMethod,
  formatLogTimestamp,
  getSeverityVariant,
  getStatusVariant,
} from '../utils/filters.ts';
import {
  buildTraceSearchRequest,
  copyTextToClipboard,
  extractAllFields,
  extractHttpSnapshots,
  isSameLogRecord,
  parseStacktraceLines,
} from '../utils/logDetail.ts';
import { JsonTreeView } from './JsonTreeView.tsx';

export type DetailTabKey = 'http' | 'exception' | 'trace' | 'fields';

interface LogDetailDrawerProps {
  item: LogItem | null;
  activeTimeRange: { start: string; end: string };
  onClose: () => void;
  onSelectLog: (item: LogItem) => void;
}

export function LogDetailDrawer({
  item,
  activeTimeRange,
  onClose,
  onSelectLog,
}: LogDetailDrawerProps) {
  const [activeTab, setActiveTab] = useState<DetailTabKey>('http');
  const [copiedId, setCopiedId] = useState<string | null>(null);

  // 链路日志状态（按 trace_id 复用 POST /api/search 正序拉取）
  const [traceItems, setTraceItems] = useState<LogItem[]>([]);
  const [traceTotal, setTraceTotal] = useState(0);
  const [traceLoading, setTraceLoading] = useState(false);
  const [traceError, setTraceError] = useState<string | null>(null);
  const [traceRetryTick, setTraceRetryTick] = useState(0);

  // 全部字段标签页检索与分类筛选
  const [fieldQuery, setFieldQuery] = useState('');
  const [fieldCategory, setFieldCategory] = useState<'all' | 'canonical' | 'raw'>('all');

  // 支持按 Escape 键快速关闭抽屉
  useEffect(() => {
    if (!item) {
      return;
    }
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [item, onClose]);

  const currentTraceId = (item?.trace_id || '').trim();
  const currentItemTime = item?._time || '';

  // 仅当 trace_id 变化或用户点击重试时拉取同一 trace_id 的按时间正序关联日志，
  // 在同一链路的不同日志间切换时无需重复请求
  useEffect(() => {
    if (!item || !currentTraceId) {
      setTraceItems([]);
      setTraceTotal(0);
      setTraceError(null);
      setTraceLoading(false);
      return;
    }

    const req = buildTraceSearchRequest(item, activeTimeRange, 200);
    if (!req) {
      setTraceItems([]);
      setTraceTotal(0);
      return;
    }

    const controller = new AbortController();
    setTraceLoading(true);
    setTraceError(null);

    fetchLogs(req, controller.signal)
      .then((res) => {
        setTraceItems(res.items);
        setTraceTotal(res.total);
      })
      .catch((err: unknown) => {
        if (isAbortError(err)) {
          return;
        }
        setTraceError(err instanceof Error ? err.message : '链路日志加载失败');
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setTraceLoading(false);
        }
      });

    return () => controller.abort();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [currentTraceId, traceRetryTick]);

  // 切换日志条目时若之前在筛选字段，保持交互顺滑；仅在关闭时清理筛选条件
  useEffect(() => {
    if (!item) {
      setFieldQuery('');
      setFieldCategory('all');
    }
  }, [item]);

  const snapshots = useMemo(
    () => (item ? extractHttpSnapshots(item) : { request: null, response: null, hasRequestParamsOrBody: false }),
    [item],
  );

  const stackLines = useMemo(
    () =>
      item
        ? parseStacktraceLines(
            item['exception.stacktrace'],
            item['code.filepath'],
            item['code.lineno'],
          )
        : [],
    [item],
  );

  const allFields = useMemo(() => (item ? extractAllFields(item) : []), [item]);

  const filteredFields = useMemo(() => {
    const q = fieldQuery.trim().toLowerCase();
    return allFields.filter((f) => {
      if (fieldCategory !== 'all' && f.category !== fieldCategory) {
        return false;
      }
      if (!q) {
        return true;
      }
      return (
        f.key.toLowerCase().includes(q) ||
        f.displayValue.toLowerCase().includes(q)
      );
    });
  }, [allFields, fieldCategory, fieldQuery]);

  if (!item) {
    return null;
  }

  const sevVariant = getSeverityVariant(item.severity_text);
  const statusVariant = getStatusVariant(item['http.response.status_code']);
  const hasException = Boolean(
    item['exception.type'] || item['exception.message'] || item['exception.stacktrace'],
  );
  const codeLocation = item['code.filepath']
    ? typeof item['code.lineno'] === 'number'
      ? `${item['code.filepath']}:${item['code.lineno']}`
      : item['code.filepath']
    : '';
  const httpEndpoint = [item['http.request.method'], item['http.route']].filter(Boolean).join(' ');

  const triggerCopy = (id: string, text: string) => {
    if (!text) {
      return;
    }
    void copyTextToClipboard(text).then((ok) => {
      if (!ok) {
        return;
      }
      setCopiedId(id);
      window.setTimeout(() => {
        setCopiedId((prev) => (prev === id ? null : prev));
      }, 1500);
    });
  };

  return (
    <div className="drawer-backdrop" onClick={onClose} role="presentation">
      <aside
        className="detail-drawer"
        role="dialog"
        aria-modal="true"
        aria-label="日志详情抽屉"
        onClick={(e) => e.stopPropagation()}
      >
        {/* 顶部栏：级别、时间与关闭按钮 */}
        <div className="drawer-header">
          <div className="drawer-title-row">
            <span className={`level-badge level-${sevVariant}`}>
              {item.severity_text || 'INFO'}
            </span>
            <h3 className="drawer-title">日志详情</h3>
            <span className="drawer-timestamp mono" title={currentItemTime}>
              {formatLogTimestamp(currentItemTime)}
            </span>
            {item['deployment.environment.name'] && (
              <span className="drawer-env-pill mono">{item['deployment.environment.name']}</span>
            )}
          </div>
          <button
            type="button"
            className="drawer-close-btn"
            onClick={onClose}
            aria-label="关闭抽屉"
            title="关闭 (Esc)"
          >
            ✕
          </button>
        </div>

        {/* 错误定位与请求上下文高亮头部 */}
        <div className="drawer-context-header">
          {/* 异常类型与代码定位醒目提示条 */}
          {(item['exception.type'] || codeLocation) && (
            <div className={`error-location-banner ${item['exception.type'] ? 'has-exception' : ''}`}>
              {item['exception.type'] && (
                <div className="exception-type-highlight">
                  <span className="banner-tag">EXCEPTION</span>
                  <span className="mono exception-type-text" title={item['exception.type']}>
                    {item['exception.type']}
                  </span>
                </div>
              )}
              {codeLocation && (
                <div className="code-location-pill" title={`代码定位：${codeLocation}`}>
                  <span className="code-loc-label">定位</span>
                  <span className="mono code-loc-value">{codeLocation}</span>
                </div>
              )}
            </div>
          )}

          {/* 消息摘要 */}
          <div className="drawer-msg-summary" title={item._msg}>
            {item._msg || '-'}
          </div>

          {/* 控制器/方法/HTTP 上下文结构化网格 */}
          <div className="context-meta-grid">
            <div className="context-meta-item">
              <span className="context-meta-label">service.name</span>
              <span className="context-meta-value mono">{item['service.name'] || '-'}</span>
            </div>

            <div className="context-meta-item">
              <span className="context-meta-label">app.handler_method</span>
              <span className="context-meta-value mono">{item['app.handler_method'] || '-'}</span>
            </div>

            <div className="context-meta-item context-span-2">
              <span className="context-meta-label">app.controller_class</span>
              <span className="context-meta-value mono" title={item['app.controller_class'] || ''}>
                {item['app.controller_class'] || '-'}
              </span>
            </div>

            <div className="context-meta-item context-span-2">
              <span className="context-meta-label">app.handler_signature</span>
              <span className="context-meta-value mono" title={item['app.handler_signature'] || ''}>
                {item['app.handler_signature'] || '-'}
              </span>
            </div>

            <div className="context-meta-item context-span-2">
              <span className="context-meta-label">HTTP 请求 / 状态 / 耗时</span>
              <div className="context-http-row mono">
                {item['http.request.method'] && (
                  <span className="http-method-tag">{item['http.request.method']}</span>
                )}
                <span className="context-route-text" title={httpEndpoint}>
                  {item['http.route'] || '-'}
                </span>
                {typeof item['http.response.status_code'] === 'number' && (
                  <span className={`status-code status-${statusVariant}`}>
                    {item['http.response.status_code']}
                  </span>
                )}
                {typeof item.duration_ms === 'number' && (
                  <span className="duration-pill">{item.duration_ms} ms</span>
                )}
              </div>
            </div>

            <div className="context-meta-item context-span-2">
              <span className="context-meta-label">trace_id</span>
              <div className="copyable-id-row">
                <span className="mono id-text" title={item.trace_id || ''}>
                  {item.trace_id || '-'}
                </span>
                {item.trace_id && (
                  <button
                    type="button"
                    className={`mini-copy-btn ${copiedId === 'trace_id' ? 'copied' : ''}`}
                    onClick={() => triggerCopy('trace_id', item.trace_id || '')}
                  >
                    {copiedId === 'trace_id' ? '已复制' : '复制'}
                  </button>
                )}
              </div>
            </div>

            <div className="context-meta-item context-span-2">
              <span className="context-meta-label">request_id</span>
              <div className="copyable-id-row">
                <span className="mono id-text" title={item.request_id || ''}>
                  {item.request_id || '-'}
                </span>
                {item.request_id && (
                  <button
                    type="button"
                    className={`mini-copy-btn ${copiedId === 'request_id' ? 'copied' : ''}`}
                    onClick={() => triggerCopy('request_id', item.request_id || '')}
                  >
                    {copiedId === 'request_id' ? '已复制' : '复制'}
                  </button>
                )}
              </div>
            </div>
          </div>
        </div>

        {/* 四个详情标签页导航 */}
        <div className="drawer-tabs" role="tablist" aria-label="日志详情标签页">
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'http'}
            className={`drawer-tab-btn ${activeTab === 'http' ? 'active' : ''}`}
            onClick={() => setActiveTab('http')}
          >
            请求/响应
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'exception'}
            className={`drawer-tab-btn ${activeTab === 'exception' ? 'active' : ''}`}
            onClick={() => setActiveTab('exception')}
          >
            异常堆栈
            {hasException && <span className="tab-dot-error" aria-label="包含异常" />}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'trace'}
            className={`drawer-tab-btn ${activeTab === 'trace' ? 'active' : ''}`}
            onClick={() => setActiveTab('trace')}
          >
            链路日志
            {currentTraceId && traceItems.length > 0 && (
              <span className="tab-count-badge mono">{traceItems.length}</span>
            )}
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'fields'}
            className={`drawer-tab-btn ${activeTab === 'fields' ? 'active' : ''}`}
            onClick={() => setActiveTab('fields')}
          >
            全部字段
            <span className="tab-count-badge mono">{allFields.length}</span>
          </button>
        </div>

        {/* 标签页内容区域 */}
        <div className="drawer-tab-panel" role="tabpanel">
          {/* Tab 1: 请求/响应 */}
          {activeTab === 'http' && (
            <div className="http-tab-content">
              <div className="http-split-grid">
                {/* 左侧：http.request */}
                <section className="snapshot-card" aria-label="HTTP 请求快照">
                  <div className="snapshot-card-header">
                    <div className="snapshot-title-group">
                      <span className="snapshot-title">请求快照</span>
                      <span className="mono snapshot-field-tag">http.request</span>
                    </div>
                    {snapshots.request && (
                      <button
                        type="button"
                        className={`btn btn-secondary btn-xs ${copiedId === 'http_req' ? 'btn-copied' : ''}`}
                        onClick={() =>
                          triggerCopy('http_req', JSON.stringify(snapshots.request, null, 2))
                        }
                      >
                        {copiedId === 'http_req' ? '已复制 JSON' : '复制请求 JSON'}
                      </button>
                    )}
                  </div>
                  <div className="snapshot-card-body">
                    {snapshots.request ? (
                      <JsonTreeView data={snapshots.request} defaultExpandedDepth={3} />
                    ) : (
                      <div className="snapshot-empty">当前日志未记录 http.request 快照数据。</div>
                    )}
                  </div>
                </section>

                {/* 右侧：http.response */}
                <section className="snapshot-card" aria-label="HTTP 响应快照">
                  <div className="snapshot-card-header">
                    <div className="snapshot-title-group">
                      <span className="snapshot-title">响应快照</span>
                      <span className="mono snapshot-field-tag">http.response</span>
                    </div>
                    {snapshots.response && (
                      <button
                        type="button"
                        className={`btn btn-secondary btn-xs ${copiedId === 'http_resp' ? 'btn-copied' : ''}`}
                        onClick={() =>
                          triggerCopy('http_resp', JSON.stringify(snapshots.response, null, 2))
                        }
                      >
                        {copiedId === 'http_resp' ? '已复制 JSON' : '复制响应 JSON'}
                      </button>
                    )}
                  </div>
                  <div className="snapshot-card-body">
                    {snapshots.response ? (
                      <JsonTreeView data={snapshots.response} defaultExpandedDepth={3} />
                    ) : (
                      <div className="snapshot-empty">当前日志未记录 http.response 快照数据。</div>
                    )}
                  </div>
                </section>
              </div>

              {/* 当请求/响应或参数子段为空时，清晰说明 LogLens 参数存储约定 */}
              {(!snapshots.request || !snapshots.response || !snapshots.hasRequestParamsOrBody) && (
                <div className="params-guide-banner">
                  <div className="params-guide-title">LogLens 请求参数字段说明</div>
                  <ul className="params-guide-list">
                    <li>
                      JSON 请求体位于 <code className="mono">http.request.body</code>
                    </li>
                    <li>
                      Query / 表单参数位于 <code className="mono">http.request.params</code>
                    </li>
                    <li>
                      路径变量位于 <code className="mono">http.request.path_params</code>
                    </li>
                  </ul>
                </div>
              )}
            </div>
          )}

          {/* Tab 2: 异常堆栈 */}
          {activeTab === 'exception' && (
            <div className="exception-tab-content">
              {!hasException ? (
                <div className="drawer-empty-state">
                  <div className="empty-state-title">当前日志未包含异常信息</div>
                  <div className="empty-state-desc">
                    该条记录未上报 <code className="mono">exception.type</code>、
                    <code className="mono">exception.message</code> 或{' '}
                    <code className="mono">exception.stacktrace</code> 字段。
                  </div>
                </div>
              ) : (
                <>
                  <div className="exception-summary-card">
                    <div className="exception-summary-top">
                      <div className="exception-summary-title-group">
                        <span className="level-badge level-error">EXCEPTION</span>
                        <span className="mono exception-summary-type">
                          {item['exception.type'] || 'UnknownException'}
                        </span>
                      </div>
                      <div className="exception-actions">
                        <button
                          type="button"
                          className={`btn btn-secondary btn-xs ${copiedId === 'exc_all' ? 'btn-copied' : ''}`}
                          onClick={() =>
                            triggerCopy(
                              'exc_all',
                              [
                                item['exception.type'],
                                item['exception.message'],
                                codeLocation ? `Location: ${codeLocation}` : '',
                                item['exception.stacktrace'],
                              ]
                                .filter(Boolean)
                                .join('\n'),
                            )
                          }
                        >
                          {copiedId === 'exc_all' ? '已复制' : '复制异常摘要'}
                        </button>
                        {item['exception.stacktrace'] && (
                          <button
                            type="button"
                            className={`btn btn-secondary btn-xs ${copiedId === 'exc_stack' ? 'btn-copied' : ''}`}
                            onClick={() =>
                              triggerCopy('exc_stack', item['exception.stacktrace'] || '')
                            }
                          >
                            {copiedId === 'exc_stack' ? '已复制堆栈' : '复制堆栈'}
                          </button>
                        )}
                      </div>
                    </div>

                    {item['exception.message'] && (
                      <div className="exception-message-text">{item['exception.message']}</div>
                    )}

                    {codeLocation && (
                      <div className="exception-primary-location">
                        <span className="loc-caption">主错误文件与行号：</span>
                        <code className="mono loc-highlight">{codeLocation}</code>
                      </div>
                    )}
                  </div>

                  {stackLines.length > 0 ? (
                    <div className="stacktrace-box" aria-label="异常堆栈详情">
                      <div className="stacktrace-box-header">
                        <span className="mono">exception.stacktrace</span>
                        <span className="stacktrace-line-count">共 {stackLines.length} 行</span>
                      </div>
                      <div className="stacktrace-lines mono">
                        {stackLines.map((line) => (
                          <div
                            key={line.index}
                            className={`stack-line ${
                              line.isPrimaryMatch
                                ? 'stack-line-primary'
                                : line.isFileMatch
                                  ? 'stack-line-file'
                                  : line.isHeader
                                    ? 'stack-line-header'
                                    : ''
                            }`}
                          >
                            <span className="stack-lineno">{line.index}</span>
                            <span className="stack-code">{line.text || ' '}</span>
                            {line.isPrimaryMatch && (
                              <span className="stack-match-badge">主定位帧</span>
                            )}
                          </div>
                        ))}
                      </div>
                    </div>
                  ) : (
                    <div className="drawer-empty-state">
                      <div className="empty-state-title">无详细堆栈文本</div>
                      <div className="empty-state-desc">
                        当前日志包含异常类型或消息，但未附带 <code className="mono">exception.stacktrace</code>。
                      </div>
                    </div>
                  )}
                </>
              )}
            </div>
          )}

          {/* Tab 3: 链路日志 */}
          {activeTab === 'trace' && (
            <div className="trace-tab-content">
              {!currentTraceId ? (
                <div className="drawer-empty-state">
                  <div className="empty-state-title">当前日志缺少 trace_id</div>
                  <div className="empty-state-desc">
                    该条日志未携带 <code className="mono">trace_id</code>，无法关联同链路上下游日志。
                  </div>
                </div>
              ) : (
                <>
                  <div className="trace-toolbar">
                    <div className="trace-toolbar-left">
                      <span className="trace-toolbar-label">Trace ID</span>
                      <code className="mono trace-toolbar-id">{currentTraceId}</code>
                      <span className="panel-count-pill">
                        共 {traceTotal > 0 ? traceTotal : traceItems.length} 条（按时间正序）
                      </span>
                    </div>
                    <button
                      type="button"
                      className="btn btn-secondary btn-xs"
                      disabled={traceLoading}
                      onClick={() => setTraceRetryTick((t) => t + 1)}
                    >
                      {traceLoading ? '刷新中...' : '刷新链路'}
                    </button>
                  </div>

                  {traceError ? (
                    <div className="inline-state inline-error">
                      <span>链路日志查询失败：{traceError}</span>
                      <button
                        type="button"
                        className="btn btn-secondary btn-xs"
                        onClick={() => setTraceRetryTick((t) => t + 1)}
                      >
                        重试
                      </button>
                    </div>
                  ) : traceLoading && traceItems.length === 0 ? (
                    <div className="inline-state">正在按时间正序加载同 Trace 链路日志...</div>
                  ) : traceItems.length === 0 ? (
                    <div className="drawer-empty-state">
                      <div className="empty-state-title">未查询到同 Trace 关联日志</div>
                      <div className="empty-state-desc">
                        在当前时间窗口内未检索到其他共享 <code className="mono">{currentTraceId}</code> 的日志记录。
                      </div>
                    </div>
                  ) : (
                    <div className="trace-timeline" role="list" aria-label="同链路时间轴日志">
                      {traceItems.map((traceLog, idx) => {
                        const isCurrent = isSameLogRecord(traceLog, item);
                        const tSev = getSeverityVariant(traceLog.severity_text);
                        const tStatus = getStatusVariant(traceLog['http.response.status_code']);
                        const handler = formatControllerMethod(
                          traceLog['app.controller'],
                          traceLog['app.handler_method'],
                        );
                        return (
                          <button
                            key={`${traceLog._time}-${traceLog.span_id || ''}-${idx}`}
                            type="button"
                            role="listitem"
                            className={`trace-timeline-item ${isCurrent ? 'is-current' : ''} ${
                              tSev === 'error' ? 'is-error' : ''
                            }`}
                            onClick={() => onSelectLog(traceLog)}
                          >
                            <div className="trace-step-rail" aria-hidden="true">
                              <span className={`trace-node-dot dot-${tSev}`} />
                              {idx < traceItems.length - 1 && <span className="trace-node-line" />}
                            </div>
                            <div className="trace-item-body">
                              <div className="trace-item-top">
                                <span className="mono trace-item-time">
                                  {formatLogTimestamp(traceLog._time)}
                                </span>
                                <span className={`level-badge level-${tSev}`}>
                                  {traceLog.severity_text || 'INFO'}
                                </span>
                                <span className="service-badge">
                                  {traceLog['service.name'] || '-'}
                                </span>
                                <span className="mono trace-item-handler" title={handler}>
                                  {handler}
                                </span>
                                {isCurrent && <span className="trace-current-tag">当前日志</span>}
                                <span className="trace-item-metrics mono">
                                  {typeof traceLog['http.response.status_code'] === 'number' && (
                                    <span className={`status-code status-${tStatus}`}>
                                      {traceLog['http.response.status_code']}
                                    </span>
                                  )}
                                  {typeof traceLog.duration_ms === 'number' && (
                                    <span className="trace-duration">{traceLog.duration_ms} ms</span>
                                  )}
                                </span>
                              </div>
                              <div className="trace-item-route mono">
                                {traceLog['http.request.method'] && (
                                  <span className="http-method-tag">
                                    {traceLog['http.request.method']}
                                  </span>
                                )}
                                <span>{traceLog['http.route'] || '-'}</span>
                              </div>
                              <div className="trace-item-msg">{traceLog._msg || '-'}</div>
                            </div>
                          </button>
                        );
                      })}
                    </div>
                  )}
                </>
              )}
            </div>
          )}

          {/* Tab 4: 全部字段 */}
          {activeTab === 'fields' && (
            <div className="fields-tab-content">
              <div className="fields-toolbar">
                <input
                  type="text"
                  className="fields-search-input"
                  value={fieldQuery}
                  onChange={(e) => setFieldQuery(e.target.value)}
                  placeholder="按字段名或字段值筛选..."
                  aria-label="筛选字段"
                />
                <div className="sort-tabs" role="group" aria-label="字段分类筛选">
                  <button
                    type="button"
                    className={`sort-tab ${fieldCategory === 'all' ? 'active' : ''}`}
                    onClick={() => setFieldCategory('all')}
                  >
                    全部 ({allFields.length})
                  </button>
                  <button
                    type="button"
                    className={`sort-tab ${fieldCategory === 'canonical' ? 'active' : ''}`}
                    onClick={() => setFieldCategory('canonical')}
                  >
                    规范字段 ({allFields.filter((f) => f.category === 'canonical').length})
                  </button>
                  <button
                    type="button"
                    className={`sort-tab ${fieldCategory === 'raw' ? 'active' : ''}`}
                    onClick={() => setFieldCategory('raw')}
                  >
                    原始/扩展 ({allFields.filter((f) => f.category === 'raw').length})
                  </button>
                </div>
                <button
                  type="button"
                  className={`btn btn-secondary btn-xs ${copiedId === 'all_fields_json' ? 'btn-copied' : ''}`}
                  onClick={() => {
                    const obj: Record<string, unknown> = {};
                    for (const f of allFields) {
                      obj[f.key] = f.value;
                    }
                    triggerCopy('all_fields_json', JSON.stringify(obj, null, 2));
                  }}
                >
                  {copiedId === 'all_fields_json' ? '已复制 JSON' : '复制全部 JSON'}
                </button>
              </div>

              {filteredFields.length === 0 ? (
                <div className="drawer-empty-state">
                  <div className="empty-state-title">没有匹配的字段</div>
                  <div className="empty-state-desc">请尝试清除搜索关键词或切换字段分类。</div>
                </div>
              ) : (
                <div className="fields-table-wrap">
                  <table className="admin-table fields-table">
                    <thead>
                      <tr>
                        <th className="col-field-name">字段名</th>
                        <th className="col-field-cat">类别</th>
                        <th className="col-field-val">字段值</th>
                        <th className="col-field-act">操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {filteredFields.map((field) => {
                        const copyKey = `field:${field.key}`;
                        return (
                          <tr key={field.key}>
                            <td className="col-field-name mono">{field.key}</td>
                            <td className="col-field-cat">
                              <span
                                className={`field-cat-badge ${
                                  field.category === 'canonical' ? 'cat-canonical' : 'cat-raw'
                                }`}
                              >
                                {field.category === 'canonical' ? '规范' : '原始'}
                              </span>
                            </td>
                            <td className="col-field-val mono">
                              <pre className="field-val-pre">{field.displayValue}</pre>
                            </td>
                            <td className="col-field-act">
                              <button
                                type="button"
                                className={`mini-copy-btn ${copiedId === copyKey ? 'copied' : ''}`}
                                onClick={() => triggerCopy(copyKey, field.copyValue)}
                              >
                                {copiedId === copyKey ? '已复制' : '复制'}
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
          )}
        </div>
      </aside>
    </div>
  );
}
