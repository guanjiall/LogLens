// 方法错误排行面板（POST /api/methods/ranking），支持点击下钻至对应方法的 ERROR 日志

import type {
  FilterState,
  MethodRankingItem,
  MethodRankingResponse,
  RankingSortBy,
} from '../types/api.ts';
import { formatControllerMethod, formatErrorRate } from '../utils/filters.ts';

interface MethodRankingPanelProps {
  ranking: MethodRankingResponse | null;
  loading: boolean;
  error: string | null;
  sortBy: RankingSortBy;
  activeFilter: FilterState;
  onSortChange: (sortBy: RankingSortBy) => void;
  onSelectMethod: (item: MethodRankingItem) => void;
  onRetry: () => void;
}

export function MethodRankingPanel({
  ranking,
  loading,
  error,
  sortBy,
  activeFilter,
  onSortChange,
  onSelectMethod,
  onRetry,
}: MethodRankingPanelProps) {
  const items = ranking?.items ?? [];

  return (
    <section className="panel-card ranking-panel" aria-label="方法错误排行">
      <div className="panel-header">
        <div className="panel-title-group">
          <h2 className="panel-title">方法错误排行</h2>
          <span className="panel-count-pill">{items.length} 项</span>
          <span className="panel-hint">点击任意方法行自动填充服务/Controller/方法并筛选 ERROR 日志</span>
        </div>

        <div className="sort-tabs" role="tablist" aria-label="方法排行排序方式">
          {(
            [
              { value: 'error', label: '按错误数' },
              { value: 'error_rate', label: '按错误率' },
              { value: 'total', label: '按总量' },
            ] as const
          ).map((tab) => (
            <button
              key={tab.value}
              type="button"
              role="tab"
              aria-selected={sortBy === tab.value}
              className={`sort-tab ${sortBy === tab.value ? 'active' : ''}`}
              onClick={() => onSortChange(tab.value)}
            >
              {tab.label}
            </button>
          ))}
        </div>
      </div>

      {error ? (
        <div className="inline-state inline-error">
          <span>方法排行加载失败：{error}</span>
          <button type="button" className="btn btn-secondary btn-sm" onClick={onRetry}>
            重试
          </button>
        </div>
      ) : loading && items.length === 0 ? (
        <div className="inline-state">正在统计方法错误排行...</div>
      ) : items.length === 0 ? (
        <div className="inline-state">当前筛选条件下暂无方法聚合记录</div>
      ) : (
        <div className="ranking-table-wrap">
          <table className="admin-table ranking-table">
            <thead>
              <tr>
                <th className="col-rank">#</th>
                <th>Controller.method()</th>
                <th className="col-svc">服务</th>
                <th className="col-num">总日志</th>
                <th className="col-num">ERROR</th>
                <th className="col-num">错误率</th>
                <th className="col-ratio">正常 / 错误占比</th>
              </tr>
            </thead>
            <tbody>
              {items.map((item, idx) => {
                const isDrilled =
                  activeFilter.service === item['service.name'] &&
                  activeFilter.controller === item['app.controller'] &&
                  activeFilter.method === item['app.handler_method'] &&
                  activeFilter.level === 'ERROR';
                const errPct = Math.min(100, Math.max(0, item.error_rate * 100));
                const normalPct = Math.max(0, 100 - errPct);

                return (
                  <tr
                    key={`${item['service.name']}-${item['app.controller_class']}-${item['app.handler_method']}-${idx}`}
                    className={`clickable-row ${isDrilled ? 'row-active' : ''}`}
                    onClick={() => onSelectMethod(item)}
                    title={`点击下钻：${item['service.name']} / ${formatControllerMethod(item['app.controller'], item['app.handler_method'])} (ERROR)`}
                  >
                    <td className="col-rank mono">{idx + 1}</td>
                    <td>
                      <div className="method-primary mono">
                        {formatControllerMethod(item['app.controller'], item['app.handler_method'])}
                      </div>
                      {item['app.controller_class'] && (
                        <div className="method-class mono" title={item['app.controller_class']}>
                          {item['app.controller_class']}
                        </div>
                      )}
                    </td>
                    <td className="col-svc">
                      <span className="service-badge">{item['service.name'] || '-'}</span>
                    </td>
                    <td className="col-num mono">{item.total.toLocaleString()}</td>
                    <td className={`col-num mono ${item.error > 0 ? 'text-error strong' : ''}`}>
                      {item.error.toLocaleString()}
                    </td>
                    <td className={`col-num mono ${item.error_rate > 0 ? 'text-error strong' : ''}`}>
                      {formatErrorRate(item.error_rate)}
                    </td>
                    <td className="col-ratio">
                      <div
                        className="ratio-bar"
                        title={`正常 ${normalPct.toFixed(1)}% / 错误 ${errPct.toFixed(1)}%`}
                      >
                        {normalPct > 0 && (
                          <div className="ratio-normal" style={{ width: `${normalPct}%` }} />
                        )}
                        {errPct > 0 && (
                          <div className="ratio-error" style={{ width: `${errPct}%` }} />
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
