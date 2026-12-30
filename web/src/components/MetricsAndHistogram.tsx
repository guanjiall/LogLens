// 概览指标条 + 按严重级别堆叠的时间分布直方图（支持单桶点击、连续拖选与一键清除桶筛选）

import { useEffect, useRef, useState } from 'react';
import type { BucketTimeFilter, HistogramBucket, HistogramResponse } from '../types/api.ts';
import {
  formatCompactCount,
  formatErrorRate,
  formatShortDateTime,
} from '../utils/filters.ts';

interface MetricsAndHistogramProps {
  histogram: HistogramResponse | null;
  loading: boolean;
  error: string | null;
  bucketFilter: BucketTimeFilter | null;
  onSelectBuckets: (startIndex: number, endIndex: number) => void;
  onClearBucketFilter: () => void;
  onRetry: () => void;
}

export function MetricsAndHistogram({
  histogram,
  loading,
  error,
  bucketFilter,
  onSelectBuckets,
  onClearBucketFilter,
  onRetry,
}: MetricsAndHistogramProps) {
  const [dragStartIdx, setDragStartIdx] = useState<number | null>(null);
  const [dragCurrentIdx, setDragCurrentIdx] = useState<number | null>(null);
  const [hoveredIdx, setHoveredIdx] = useState<number | null>(null);
  // 使用 ref 同步记录拖拽起止索引，保证快速点击与跨区域松手均能准确提交
  const dragRef = useRef<{ start: number | null; current: number | null }>({
    start: null,
    current: null,
  });

  const buckets = histogram?.buckets ?? [];

  // 全局监听 mouseup，确保鼠标在图表内或拖出图表区域释放时都能提交选区
  useEffect(() => {
    const handleMouseUp = () => {
      const start = dragRef.current.start;
      if (start !== null) {
        const end = dragRef.current.current ?? start;
        dragRef.current = { start: null, current: null };
        setDragStartIdx(null);
        setDragCurrentIdx(null);
        onSelectBuckets(start, end);
      }
    };
    window.addEventListener('mouseup', handleMouseUp);
    return () => window.removeEventListener('mouseup', handleMouseUp);
  }, [onSelectBuckets]);

  const maxBucketTotal = buckets.reduce((max, b) => (b.total > max ? b.total : max), 0);
  const selectionMin =
    dragStartIdx !== null && dragCurrentIdx !== null
      ? Math.min(dragStartIdx, dragCurrentIdx)
      : null;
  const selectionMax =
    dragStartIdx !== null && dragCurrentIdx !== null
      ? Math.max(dragStartIdx, dragCurrentIdx)
      : null;

  // 根据桶数量动态控制 X 轴刻度稀疏步长，避免标签重叠
  const xLabelStep = buckets.length <= 12 ? 1 : buckets.length <= 24 ? 2 : Math.ceil(buckets.length / 10);
  const showDateInAxis =
    buckets.length >= 2 &&
    buckets[0].start.slice(0, 10) !== buckets[buckets.length - 1].end.slice(0, 10);

  const hoveredBucket: HistogramBucket | null =
    hoveredIdx !== null && hoveredIdx >= 0 && hoveredIdx < buckets.length
      ? buckets[hoveredIdx]
      : null;

  const totalLogs = histogram?.total ?? 0;
  const errorTotal = histogram?.error_total ?? 0;
  const warnTotal = histogram?.warn_total ?? 0;
  const normalTotal = histogram?.normal_total ?? 0;
  const errorRate = histogram?.error_rate ?? 0;

  return (
    <section className="analytics-card" aria-label="日志概览与时间分布直方图">
      {/* 顶部概览指标条 */}
      <div className="metrics-strip">
        <div className="metric-cell">
          <div className="metric-label">日志总数</div>
          <div className="metric-value">
            {loading && !histogram ? '—' : totalLogs.toLocaleString()}
          </div>
          <div className="metric-sub">
            正常 {normalTotal.toLocaleString()} · 警告 {warnTotal.toLocaleString()}
          </div>
        </div>

        <div className="metric-cell">
          <div className="metric-label">ERROR 数量</div>
          <div className={`metric-value ${errorTotal > 0 ? 'text-error' : ''}`}>
            {loading && !histogram ? '—' : errorTotal.toLocaleString()}
          </div>
          <div className="metric-sub">包含 ERROR 与 FATAL 级别</div>
        </div>

        <div className="metric-cell">
          <div className="metric-label">错误率</div>
          <div className={`metric-value ${errorRate > 0 ? 'text-error' : 'text-ok'}`}>
            {loading && !histogram ? '—' : formatErrorRate(errorRate)}
          </div>
          <div className="metric-sub">ERROR / 日志总数</div>
        </div>
      </div>

      {/* 直方图标题与图例/交互提示 */}
      <div className="histogram-header">
        <div className="histogram-title-group">
          <h2 className="panel-title">日志时间分布</h2>
          {histogram && (
            <span className="granularity-badge">
              自适应粒度: {histogram.interval} ({histogram.bucket_seconds}s)
            </span>
          )}
          <span className="histogram-hint">点击单柱或横向拖拽连续柱体可按时间桶下钻</span>
        </div>

        <div className="histogram-right-controls">
          {bucketFilter && (
            <div className="bucket-filter-banner">
              <span>
                已按时间桶筛选：{formatShortDateTime(bucketFilter.start)} ~{' '}
                {formatShortDateTime(bucketFilter.end)}
              </span>
              <button
                type="button"
                className="btn-clear-bucket"
                onClick={onClearBucketFilter}
              >
                清除时间桶筛选
              </button>
            </div>
          )}

          <div className="histogram-legend" aria-label="柱状图颜色图例">
            <span className="legend-item">
              <i className="legend-dot dot-normal" /> 正常
            </span>
            <span className="legend-item">
              <i className="legend-dot dot-warn" /> WARN
            </span>
            <span className="legend-item">
              <i className="legend-dot dot-error" /> ERROR
            </span>
          </div>
        </div>
      </div>

      {/* 直方图主体 */}
      <div className="histogram-body">
        {error ? (
          <div className="inline-state inline-error">
            <span>时间分布加载失败：{error}</span>
            <button type="button" className="btn btn-secondary btn-sm" onClick={onRetry}>
              重试
            </button>
          </div>
        ) : loading && buckets.length === 0 ? (
          <div className="inline-state">正在加载时间分布直方图...</div>
        ) : buckets.length === 0 ? (
          <div className="inline-state">当前筛选条件下暂无时间分布数据</div>
        ) : (
          <div
            className={`histogram-chart-shell ${dragStartIdx !== null ? 'is-dragging' : ''}`}
            onMouseLeave={() => setHoveredIdx(null)}
          >
            {/* 悬浮 Tooltip */}
            {hoveredBucket && hoveredIdx !== null && (
              <div
                className="histogram-tooltip"
                style={{
                  left: `${Math.min(84, Math.max(16, ((hoveredIdx + 0.5) / buckets.length) * 100))}%`,
                }}
                role="status"
              >
                <div className="tooltip-window">
                  {formatShortDateTime(hoveredBucket.start)} ~{' '}
                  {formatShortDateTime(hoveredBucket.end, false)}
                </div>
                <div className="tooltip-grid">
                  <span>总数</span>
                  <strong>{hoveredBucket.total.toLocaleString()}</strong>
                  <span className="c-normal">正常</span>
                  <strong>{hoveredBucket.normal.toLocaleString()}</strong>
                  <span className="c-warn">WARN</span>
                  <strong>{hoveredBucket.warn.toLocaleString()}</strong>
                  <span className="c-error">ERROR</span>
                  <strong>
                    {hoveredBucket.error.toLocaleString()} ({formatErrorRate(hoveredBucket.error_rate)})
                  </strong>
                </div>
              </div>
            )}

            <div className="histogram-bars-row" role="list" aria-label="时间桶堆叠柱状图">
              {buckets.map((bucket, idx) => {
                const isSelected =
                  selectionMin !== null &&
                  selectionMax !== null &&
                  idx >= selectionMin &&
                  idx <= selectionMax;
                const heightPct =
                  maxBucketTotal > 0 && bucket.total > 0
                    ? Math.max(6, (bucket.total / maxBucketTotal) * 100)
                    : 0;
                const errorPct = bucket.total > 0 ? (bucket.error / bucket.total) * 100 : 0;
                const warnPct = bucket.total > 0 ? (bucket.warn / bucket.total) * 100 : 0;
                const normalPct = bucket.total > 0 ? (bucket.normal / bucket.total) * 100 : 0;
                const showAxisLabel = idx % xLabelStep === 0 || idx === buckets.length - 1;

                return (
                  <div
                    key={bucket.start}
                    role="listitem"
                    tabIndex={0}
                    className={`histogram-col ${isSelected ? 'selected' : ''} ${
                      hoveredIdx === idx ? 'hovered' : ''
                    }`}
                    onMouseDown={(e) => {
                      e.preventDefault();
                      dragRef.current = { start: idx, current: idx };
                      setDragStartIdx(idx);
                      setDragCurrentIdx(idx);
                    }}
                    onMouseEnter={() => {
                      setHoveredIdx(idx);
                      if (dragRef.current.start !== null) {
                        dragRef.current.current = idx;
                        setDragCurrentIdx(idx);
                      }
                    }}
                    onKeyDown={(e) => {
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault();
                        onSelectBuckets(idx, idx);
                      }
                    }}
                    aria-label={`${formatShortDateTime(bucket.start)} 共 ${bucket.total} 条，ERROR ${bucket.error} 条 (${formatErrorRate(bucket.error_rate)})`}
                  >
                    {/* 柱顶标签：总数与 ERROR 占比 */}
                    <div className="bar-top-label">
                      {bucket.total > 0 ? (
                        <>
                          <span className="bar-count">{formatCompactCount(bucket.total)}</span>
                          <span
                            className={`bar-err-pct ${bucket.error > 0 ? 'has-error' : ''}`}
                          >
                            {formatErrorRate(bucket.error_rate)}
                          </span>
                        </>
                      ) : (
                        <span className="bar-count muted">0</span>
                      )}
                    </div>

                    {/* 堆叠柱体区域（由下至上：绿色正常 / 橙色 WARN / 红色 ERROR） */}
                    <div className="bar-track">
                      {bucket.total > 0 && (
                        <div className="bar-stack" style={{ height: `${heightPct}%` }}>
                          {bucket.error > 0 && (
                            <div
                              className="bar-seg seg-error"
                              style={{ height: `${errorPct}%` }}
                            />
                          )}
                          {bucket.warn > 0 && (
                            <div
                              className="bar-seg seg-warn"
                              style={{ height: `${warnPct}%` }}
                            />
                          )}
                          {bucket.normal > 0 && (
                            <div
                              className="bar-seg seg-normal"
                              style={{ height: `${normalPct}%` }}
                            />
                          )}
                        </div>
                      )}
                    </div>

                    {/* X 轴时间刻度 */}
                    <div className="bar-x-label">
                      {showAxisLabel ? formatShortDateTime(bucket.start, showDateInAxis) : ''}
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
        )}
      </div>
    </section>
  );
}
