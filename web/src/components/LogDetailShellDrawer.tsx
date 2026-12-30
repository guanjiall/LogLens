// 最小化右侧日志摘要抽屉壳（PR 4 边界：仅展示已拉取的当前行摘要字段，不使用任何模拟数据）

import { useEffect } from 'react';
import type { LogItem } from '../types/api.ts';
import {
  formatControllerMethod,
  formatLogTimestamp,
  getSeverityVariant,
} from '../utils/filters.ts';

interface LogDetailShellDrawerProps {
  item: LogItem | null;
  onClose: () => void;
}

export function LogDetailShellDrawer({ item, onClose }: LogDetailShellDrawerProps) {
  // 支持按 Esc 快速关闭抽屉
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

  if (!item) {
    return null;
  }

  const sevVariant = getSeverityVariant(item.severity_text);

  return (
    <div className="drawer-backdrop" onClick={onClose} role="presentation">
      <aside
        className="detail-drawer"
        role="dialog"
        aria-label="日志行摘要"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="drawer-header">
          <div className="drawer-title-row">
            <span className={`level-badge level-${sevVariant}`}>
              {item.severity_text || 'INFO'}
            </span>
            <h3 className="drawer-title">日志摘要</h3>
          </div>
          <button
            type="button"
            className="drawer-close-btn"
            onClick={onClose}
            aria-label="关闭抽屉"
          >
            ✕
          </button>
        </div>

        <div className="drawer-body">
          <div className="drawer-section">
            <div className="drawer-section-label">消息内容 (_msg)</div>
            <div className="drawer-message-box">{item._msg || '-'}</div>
          </div>

          <div className="drawer-section">
            <div className="drawer-section-label">已拉取字段摘要</div>
            <dl className="summary-kv-list">
              <dt>_time</dt>
              <dd className="mono">{formatLogTimestamp(item._time)}</dd>

              <dt>service.name</dt>
              <dd className="mono">{item['service.name'] || '-'}</dd>

              <dt>deployment.environment.name</dt>
              <dd className="mono">{item['deployment.environment.name'] || '-'}</dd>

              <dt>service.instance.id</dt>
              <dd className="mono">{item['service.instance.id'] || '-'}</dd>

              <dt>Controller.method</dt>
              <dd className="mono">
                {formatControllerMethod(item['app.controller'], item['app.handler_method'])}
              </dd>

              <dt>app.controller_class</dt>
              <dd className="mono">{item['app.controller_class'] || '-'}</dd>

              <dt>HTTP 路由</dt>
              <dd className="mono">
                {[item['http.request.method'], item['http.route']].filter(Boolean).join(' ') || '-'}
              </dd>

              <dt>http.response.status_code</dt>
              <dd className="mono">
                {typeof item['http.response.status_code'] === 'number'
                  ? item['http.response.status_code']
                  : '-'}
              </dd>

              <dt>duration_ms</dt>
              <dd className="mono">
                {typeof item.duration_ms === 'number' ? `${item.duration_ms} ms` : '-'}
              </dd>

              <dt>trace_id</dt>
              <dd className="mono">{item.trace_id || '-'}</dd>

              <dt>span_id</dt>
              <dd className="mono">{item.span_id || '-'}</dd>

              <dt>request_id</dt>
              <dd className="mono">{item.request_id || '-'}</dd>
            </dl>
          </div>

          <div className="drawer-pr5-notice">
            <strong>PR 5 预告：</strong>
            完整的请求/响应 JSON 视图、异常堆栈展开、同 Trace 关联日志以及全部原始字段标签页将在
            Phase 1 PR 5 中接入后端详情接口后提供。
          </div>
        </div>
      </aside>
    </div>
  );
}
