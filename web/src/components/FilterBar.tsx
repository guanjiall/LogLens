// 单行筛选栏组件（关键词固定位于最右侧，支持级联分面下拉与快捷/自定义时间范围选择）

import { useEffect, useRef, useState } from 'react';
import type {
  FacetsResponse,
  FilterState,
  LogLevelFilter,
  TimePreset,
} from '../types/api.ts';
import {
  LEVEL_OPTIONS,
  TIME_PRESETS,
  formatShortDateTime,
  fromDateTimeLocalValue,
  getEffectiveTimeRange,
  toDateTimeLocalValue,
} from '../utils/filters.ts';

interface FilterBarProps {
  filter: FilterState;
  keywordDraft: string;
  facets: FacetsResponse | null;
  facetsLoading: boolean;
  searching: boolean;
  savedQueriesCount: number;
  savedActionNotice: string | null;
  onKeywordDraftChange: (value: string) => void;
  onPresetChange: (preset: Exclude<TimePreset, 'custom'>) => void;
  onCustomTimeApply: (startISO: string, endISO: string) => void;
  onCascadingChange: (field: 'env' | 'service' | 'controller' | 'method', value: string) => void;
  onLevelChange: (level: LogLevelFilter) => void;
  onSearchSubmit: () => void;
  onReset: () => void;
  onOpenSaveQuery: () => void;
  onOpenSavedQueries: () => void;
  onCopyShareLink: () => void;
}

export function FilterBar({
  filter,
  keywordDraft,
  facets,
  facetsLoading,
  searching,
  savedQueriesCount,
  savedActionNotice,
  onKeywordDraftChange,
  onPresetChange,
  onCustomTimeApply,
  onCascadingChange,
  onLevelChange,
  onSearchSubmit,
  onReset,
  onOpenSaveQuery,
  onOpenSavedQueries,
  onCopyShareLink,
}: FilterBarProps) {
  const [timeOpen, setTimeOpen] = useState(false);
  const [customStart, setCustomStart] = useState('');
  const [customEnd, setCustomEnd] = useState('');
  const [timeError, setTimeError] = useState<string | null>(null);
  const popoverRef = useRef<HTMLDivElement | null>(null);

  const effectiveRange = getEffectiveTimeRange(filter);

  // 打开时间面板时同步当前起止时间到自定义输入框
  useEffect(() => {
    if (timeOpen) {
      setCustomStart(toDateTimeLocalValue(effectiveRange.start));
      setCustomEnd(toDateTimeLocalValue(effectiveRange.end));
      setTimeError(null);
    }
  }, [timeOpen, effectiveRange.start, effectiveRange.end]);

  // 点击面板外部时自动关闭时间选择器弹层
  useEffect(() => {
    if (!timeOpen) {
      return;
    }
    const handleOutside = (event: MouseEvent) => {
      if (popoverRef.current && !popoverRef.current.contains(event.target as Node)) {
        setTimeOpen(false);
      }
    };
    document.addEventListener('mousedown', handleOutside);
    return () => document.removeEventListener('mousedown', handleOutside);
  }, [timeOpen]);

  const handleApplyCustom = () => {
    const startISO = fromDateTimeLocalValue(customStart);
    const endISO = fromDateTimeLocalValue(customEnd);
    if (!startISO || !endISO) {
      setTimeError('请选择有效的开始与结束时间');
      return;
    }
    if (new Date(startISO).getTime() >= new Date(endISO).getTime()) {
      setTimeError('开始时间必须早于结束时间');
      return;
    }
    setTimeError(null);
    onCustomTimeApply(startISO, endISO);
    setTimeOpen(false);
  };

  // 若当前已选值暂未出现在分面列表中（例如下钻瞬间），仍保留该选项避免下拉显示空白
  const ensureSelectedOption = (
    items: ReadonlyArray<{ value: string; hits: number }> | undefined,
    selected: string,
  ) => {
    const list = items ? [...items] : [];
    if (selected && !list.some((item) => item.value === selected)) {
      list.unshift({ value: selected, hits: 0 });
    }
    return list;
  };

  const serviceOptions = ensureSelectedOption(facets?.services, filter.service);
  const envOptions = ensureSelectedOption(facets?.environments, filter.env);
  const controllerOptions = ensureSelectedOption(facets?.controllers, filter.controller);
  const methodOptions = ensureSelectedOption(facets?.methods, filter.method);

  const timeTriggerText = filter.bucketFilter
    ? `桶区间 ${formatShortDateTime(filter.bucketFilter.start)} ~ ${formatShortDateTime(filter.bucketFilter.end, false)}`
    : filter.preset === 'custom'
      ? `${formatShortDateTime(filter.start)} ~ ${formatShortDateTime(filter.end)}`
      : `最近 ${filter.preset}`;

  return (
    <section className="filter-bar-panel" aria-label="日志筛选栏">
      <form
        className="filter-row"
        onSubmit={(e) => {
          e.preventDefault();
          onSearchSubmit();
        }}
      >
        {/* 1. 时间范围选择器（快捷预设 + 自定义起止时间） */}
        <div className="filter-item filter-time-wrapper" ref={popoverRef}>
          <button
            type="button"
            className={`time-trigger-btn ${filter.bucketFilter ? 'bucket-active' : ''}`}
            onClick={() => setTimeOpen((open) => !open)}
            aria-expanded={timeOpen}
            title="选择快捷时间范围或自定义起止时间"
          >
            <span className="time-icon" aria-hidden="true">⏱</span>
            <span className="time-trigger-label">{timeTriggerText}</span>
            <span className="caret" aria-hidden="true">▾</span>
          </button>

          {timeOpen && (
            <div className="time-popover" role="dialog" aria-label="时间范围设置">
              <div className="time-popover-section">
                <div className="time-popover-title">快捷范围</div>
                <div className="preset-grid">
                  {TIME_PRESETS.map((preset) => (
                    <button
                      key={preset.value}
                      type="button"
                      className={`preset-btn ${
                        !filter.bucketFilter && filter.preset === preset.value ? 'active' : ''
                      }`}
                      onClick={() => {
                        onPresetChange(preset.value);
                        setTimeOpen(false);
                      }}
                    >
                      {preset.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="time-popover-divider" />

              <div className="time-popover-section">
                <div className="time-popover-title">自定义起止时间</div>
                <label className="custom-time-field">
                  <span>开始</span>
                  <input
                    type="datetime-local"
                    value={customStart}
                    onChange={(e) => setCustomStart(e.target.value)}
                  />
                </label>
                <label className="custom-time-field">
                  <span>结束</span>
                  <input
                    type="datetime-local"
                    value={customEnd}
                    onChange={(e) => setCustomEnd(e.target.value)}
                  />
                </label>
                {timeError && <div className="time-popover-error">{timeError}</div>}
                <div className="time-popover-actions">
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => setTimeOpen(false)}
                  >
                    取消
                  </button>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    onClick={handleApplyCustom}
                  >
                    应用时间范围
                  </button>
                </div>
              </div>
            </div>
          )}
        </div>

        {/* 2. 服务下拉（service） */}
        <div className="filter-item">
          <select
            className="filter-select"
            aria-label="服务名称"
            value={filter.service}
            onChange={(e) => onCascadingChange('service', e.target.value)}
            disabled={facetsLoading && !facets}
          >
            <option value="">服务: 全部</option>
            {serviceOptions.map((item) => (
              <option key={item.value} value={item.value}>
                {item.hits > 0 ? `${item.value} (${item.hits})` : item.value}
              </option>
            ))}
          </select>
        </div>

        {/* 3. 环境下拉（env） */}
        <div className="filter-item">
          <select
            className="filter-select filter-select-sm"
            aria-label="运行环境"
            value={filter.env}
            onChange={(e) => onCascadingChange('env', e.target.value)}
            disabled={facetsLoading && !facets}
          >
            <option value="">环境: 全部</option>
            {envOptions.map((item) => (
              <option key={item.value} value={item.value}>
                {item.hits > 0 ? `${item.value} (${item.hits})` : item.value}
              </option>
            ))}
          </select>
        </div>

        {/* 4. Controller 下拉（controller） */}
        <div className="filter-item">
          <select
            className="filter-select"
            aria-label="Controller"
            value={filter.controller}
            onChange={(e) => onCascadingChange('controller', e.target.value)}
            disabled={facetsLoading && !facets}
          >
            <option value="">Controller: 全部</option>
            {controllerOptions.map((item) => (
              <option key={item.value} value={item.value}>
                {item.hits > 0 ? `${item.value} (${item.hits})` : item.value}
              </option>
            ))}
          </select>
        </div>

        {/* 5. Method 下拉（method） */}
        <div className="filter-item">
          <select
            className="filter-select"
            aria-label="处理方法"
            value={filter.method}
            onChange={(e) => onCascadingChange('method', e.target.value)}
            disabled={facetsLoading && !facets}
          >
            <option value="">方法: 全部</option>
            {methodOptions.map((item) => (
              <option key={item.value} value={item.value}>
                {item.hits > 0 ? `${item.value} (${item.hits})` : item.value}
              </option>
            ))}
          </select>
        </div>

        {/* 6. 日志级别下拉（level） */}
        <div className="filter-item">
          <select
            className="filter-select filter-select-sm"
            aria-label="日志级别"
            value={filter.level}
            onChange={(e) => onLevelChange(e.target.value as LogLevelFilter)}
          >
            {LEVEL_OPTIONS.map((opt) => (
              <option key={opt.value || 'ALL'} value={opt.value}>
                {opt.label}
              </option>
            ))}
          </select>
        </div>

        {/* 7. 关键词输入框（固定位于最右侧）+ 查询 / 重置按钮 */}
        <div className="filter-item filter-keyword-group">
          <input
            type="search"
            className="keyword-input"
            aria-label="关键词检索"
            placeholder="关键词（支持中英文，如 订单创建失败 / timeout），回车查询"
            value={keywordDraft}
            onChange={(e) => onKeywordDraftChange(e.target.value)}
          />
          <button type="submit" className="btn btn-primary" disabled={searching}>
            {searching ? '查询中...' : '查询'}
          </button>
          <button type="button" className="btn btn-secondary" onClick={onReset}>
            重置
          </button>
        </div>
      </form>

      {/* 保存查询与分享链接工具栏 */}
      <div className="filter-saved-strip">
        <div className="filter-saved-actions">
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={onOpenSaveQuery}
          >
            保存当前查询
          </button>
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={onOpenSavedQueries}
          >
            已保存查询
            {savedQueriesCount > 0 && (
              <span className="saved-count-badge">{savedQueriesCount}</span>
            )}
          </button>
          <button
            type="button"
            className="btn btn-secondary btn-sm"
            onClick={onCopyShareLink}
            title="复制仅含安全筛选条件的分享链接"
          >
            复制分享链接
          </button>
        </div>
        {savedActionNotice && (
          <span className="filter-saved-notice" role="status">
            {savedActionNotice}
          </span>
        )}
      </div>
    </section>
  );
}
