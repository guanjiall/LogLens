// LogLens 主页面容器：统一管理筛选状态，联动刷新健康检查、分面下拉、直方图、方法排行与日志列表

import { useCallback, useEffect, useRef, useState } from 'react';
import {
  fetchFacets,
  fetchHealth,
  fetchHistogram,
  fetchLogs,
  fetchMethodRanking,
  isAbortError,
  setUnauthorizedHandler,
} from './api/client.ts';
import { AdminManagementDrawer } from './components/AdminManagementDrawer.tsx';
import { ChangePasswordModal } from './components/ChangePasswordModal.tsx';
import { FilterBar } from './components/FilterBar.tsx';
import { LogDetailDrawer } from './components/LogDetailDrawer.tsx';
import { LogTable } from './components/LogTable.tsx';
import { LoginPage } from './components/LoginPage.tsx';
import { MethodRankingPanel } from './components/MethodRankingPanel.tsx';
import { MetricsAndHistogram } from './components/MetricsAndHistogram.tsx';
import { TopBar } from './components/TopBar.tsx';
import type {
  AuthUser,
  FacetsResponse,
  FilterState,
  HealthResponse,
  HistogramResponse,
  LogItem,
  LogLevelFilter,
  MethodRankingItem,
  MethodRankingResponse,
  RankingSortBy,
  TimePreset,
} from './types/api.ts';
import {
  applyUnauthorizedReset,
  checkAuthSession,
  createInitialAuthState,
  submitLogout,
  type AuthState,
} from './utils/auth.ts';
import {
  applyBucketSelection,
  applyCascadingDropdownChange,
  applyMethodRankingDrilldown,
  buildFacetsRequest,
  buildHistogramRequest,
  buildMethodRankingRequest,
  buildSearchRequest,
  clearBucketSelection,
  computePresetTimeRange,
  createDefaultFilterState,
  getEffectiveTimeRange,
  reconcileFilterWithFacets,
} from './utils/filters.ts';
import { isSameLogRecord } from './utils/logDetail.ts';
import './App.css';

const PAGE_LIMIT = 50;

export default function App() {
  // 当前登录认证状态
  const [auth, setAuth] = useState<AuthState>(() => createInitialAuthState());
  const [loggingOut, setLoggingOut] = useState(false);

  // 顶部后端健康状态
  const [health, setHealth] = useState<HealthResponse | null>(null);
  const [healthError, setHealthError] = useState<string | null>(null);
  const [healthLoading, setHealthLoading] = useState(true);

  // 共享筛选状态（直方图、方法排行、日志列表、分面下拉统一驱动）
  const [filter, setFilter] = useState<FilterState>(() => createDefaultFilterState());
  const [keywordDraft, setKeywordDraft] = useState('');
  const [rankingSortBy, setRankingSortBy] = useState<RankingSortBy>('error');
  const [refreshTick, setRefreshTick] = useState(0);

  // 分面下拉候选项状态
  const [facets, setFacets] = useState<FacetsResponse | null>(null);
  const [facetsLoading, setFacetsLoading] = useState(false);

  // 直方图与概览指标状态
  const [histogram, setHistogram] = useState<HistogramResponse | null>(null);
  const [histogramLoading, setHistogramLoading] = useState(true);
  const [histogramError, setHistogramError] = useState<string | null>(null);

  // 方法错误排行状态
  const [ranking, setRanking] = useState<MethodRankingResponse | null>(null);
  const [rankingLoading, setRankingLoading] = useState(true);
  const [rankingError, setRankingError] = useState<string | null>(null);

  // 日志列表与分页状态
  const [logs, setLogs] = useState<LogItem[]>([]);
  const [logsTotal, setLogsTotal] = useState(0);
  const [logsHasMore, setLogsHasMore] = useState(false);
  const [logsTookMs, setLogsTookMs] = useState<number | null>(null);
  const [logsLoading, setLogsLoading] = useState(true);
  const [logsLoadingMore, setLogsLoadingMore] = useState(false);
  const [logsError, setLogsError] = useState<string | null>(null);

  // 当前正在右侧抽屉查看的日志记录（支持从主表格或链路日志标签页无缝切换）
  const [selectedLog, setSelectedLog] = useState<LogItem | null>(null);

  // 管理员用户管理抽屉与个人修改密码弹窗开关状态
  const [adminDrawerOpen, setAdminDrawerOpen] = useState(false);
  const [changePasswordOpen, setChangePasswordOpen] = useState(false);

  // 记录加载更多请求的取消控制器
  const loadMoreAbortRef = useRef<AbortController | null>(null);

  // 拉取 GET /api/health
  const loadHealth = useCallback((signal?: AbortSignal) => {
    setHealthLoading(true);
    fetchHealth(signal)
      .then((data) => {
        setHealth(data);
        setHealthError(null);
      })
      .catch((err: unknown) => {
        if (isAbortError(err)) {
          return;
        }
        setHealthError(err instanceof Error ? err.message : '无法连接后端健康接口');
      })
      .finally(() => {
        setHealthLoading(false);
      });
  }, []);

  useEffect(() => {
    const controller = new AbortController();
    loadHealth(controller.signal);
    return () => controller.abort();
  }, [loadHealth]);

  // 注册全局 401 回调：任意受保护接口返回 401 时立即清理认证状态并回到登录页
  useEffect(() => {
    setUnauthorizedHandler(() => {
      setSelectedLog(null);
      setAdminDrawerOpen(false);
      setChangePasswordOpen(false);
      setAuth((prev) => applyUnauthorizedReset(prev));
    });
    return () => setUnauthorizedHandler(null);
  }, []);

  // 页面挂载时调用 GET /api/auth/me 检查是否已存在有效会话
  useEffect(() => {
    const controller = new AbortController();
    checkAuthSession(undefined, controller.signal).then((nextState) => {
      if (!controller.signal.aborted) {
        setAuth(nextState);
      }
    });
    return () => controller.abort();
  }, []);

  const isAuthenticated = auth.status === 'authenticated' && auth.user !== null;

  // 联动拉取分面下拉候选项，并自动清理不兼容的子级已选值
  useEffect(() => {
    if (!isAuthenticated) {
      return;
    }
    const controller = new AbortController();
    setFacetsLoading(true);

    fetchFacets(buildFacetsRequest(filter), controller.signal)
      .then((data) => {
        setFacets(data);
        setFilter((prev) => {
          const { next, changed } = reconcileFilterWithFacets(prev, data);
          return changed ? next : prev;
        });
      })
      .catch((err: unknown) => {
        if (isAbortError(err)) {
          return;
        }
        // 分面加载失败时不阻塞其他区块展示，保留上次可用候选项
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setFacetsLoading(false);
        }
      });

    return () => controller.abort();
  }, [
    isAuthenticated,
    filter.start,
    filter.end,
    filter.bucketFilter?.start,
    filter.bucketFilter?.end,
    filter.env,
    filter.service,
    filter.controller,
    filter.method,
    filter.level,
    refreshTick,
  ]);

  // 联动拉取直方图与概览指标
  useEffect(() => {
    if (!isAuthenticated) {
      return;
    }
    const controller = new AbortController();
    setHistogramLoading(true);
    setHistogramError(null);

    fetchHistogram(buildHistogramRequest(filter), controller.signal)
      .then((data) => {
        setHistogram(data);
      })
      .catch((err: unknown) => {
        if (isAbortError(err)) {
          return;
        }
        setHistogramError(err instanceof Error ? err.message : '直方图加载失败');
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setHistogramLoading(false);
        }
      });

    return () => controller.abort();
  }, [isAuthenticated, filter, refreshTick]);

  // 联动拉取方法错误排行
  useEffect(() => {
    if (!isAuthenticated) {
      return;
    }
    const controller = new AbortController();
    setRankingLoading(true);
    setRankingError(null);

    fetchMethodRanking(buildMethodRankingRequest(filter, rankingSortBy), controller.signal)
      .then((data) => {
        setRanking(data);
      })
      .catch((err: unknown) => {
        if (isAbortError(err)) {
          return;
        }
        setRankingError(err instanceof Error ? err.message : '方法排行加载失败');
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setRankingLoading(false);
        }
      });

    return () => controller.abort();
  }, [isAuthenticated, filter, rankingSortBy, refreshTick]);

  // 联动拉取首页日志列表
  useEffect(() => {
    if (!isAuthenticated) {
      return;
    }
    loadMoreAbortRef.current?.abort();
    const controller = new AbortController();
    setLogsLoading(true);
    setLogsError(null);
    setSelectedLog(null);

    fetchLogs(buildSearchRequest(filter, PAGE_LIMIT, 0), controller.signal)
      .then((data) => {
        setLogs(data.items);
        setLogsTotal(data.total);
        setLogsHasMore(data.has_more);
        setLogsTookMs(data.took_ms);
      })
      .catch((err: unknown) => {
        if (isAbortError(err)) {
          return;
        }
        setLogsError(err instanceof Error ? err.message : '日志列表加载失败');
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setLogsLoading(false);
        }
      });

    return () => controller.abort();
  }, [isAuthenticated, filter, refreshTick]);

  // 加载下一页日志（追加模式）
  const handleLoadMore = useCallback(() => {
    if (logsLoadingMore || !logsHasMore) {
      return;
    }
    loadMoreAbortRef.current?.abort();
    const controller = new AbortController();
    loadMoreAbortRef.current = controller;
    setLogsLoadingMore(true);

    fetchLogs(buildSearchRequest(filter, PAGE_LIMIT, logs.length), controller.signal)
      .then((data) => {
        setLogs((prev) => [...prev, ...data.items]);
        setLogsTotal(data.total);
        setLogsHasMore(data.has_more);
        setLogsTookMs(data.took_ms);
      })
      .catch((err: unknown) => {
        if (isAbortError(err)) {
          return;
        }
        setLogsError(err instanceof Error ? err.message : '加载更多日志失败');
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setLogsLoadingMore(false);
        }
      });
  }, [filter, logs.length, logsHasMore, logsLoadingMore]);

  // 切换快捷时间预设（同时清除时间桶下钻）
  const handlePresetChange = useCallback((preset: Exclude<TimePreset, 'custom'>) => {
    const { start, end } = computePresetTimeRange(preset);
    setFilter((prev) => ({
      ...prev,
      preset,
      start,
      end,
      bucketFilter: null,
    }));
  }, []);

  // 应用自定义起止时间
  const handleCustomTimeApply = useCallback((startISO: string, endISO: string) => {
    setFilter((prev) => ({
      ...prev,
      preset: 'custom',
      start: startISO,
      end: endISO,
      bucketFilter: null,
    }));
  }, []);

  // 级联下拉变更
  const handleCascadingChange = useCallback(
    (field: 'env' | 'service' | 'controller' | 'method', value: string) => {
      setFilter((prev) => applyCascadingDropdownChange(prev, field, value));
    },
    [],
  );

  // 日志级别变更
  const handleLevelChange = useCallback((level: LogLevelFilter) => {
    setFilter((prev) => ({ ...prev, level }));
  }, []);

  // 提交关键词查询（或重新触发当前预设时间刷新）
  const handleSearchSubmit = useCallback(() => {
    const trimmed = keywordDraft.trim();
    setFilter((prev) => {
      if (prev.keyword === trimmed) {
        // 条件未变时手动递增 refreshTick 触发刷新
        setRefreshTick((t) => t + 1);
        return prev;
      }
      return {
        ...prev,
        keyword: trimmed,
      };
    });
  }, [keywordDraft]);

  // 重置所有筛选条件至默认 24h
  const handleReset = useCallback(() => {
    setKeywordDraft('');
    setSelectedLog(null);
    setFilter(createDefaultFilterState());
  }, []);

  // 直方图单桶点击或连续拖选
  const handleSelectBuckets = useCallback(
    (startIndex: number, endIndex: number) => {
      if (!histogram?.buckets.length) {
        return;
      }
      setFilter((prev) => applyBucketSelection(prev, histogram.buckets, startIndex, endIndex));
    },
    [histogram],
  );

  // 一键清除直方图时间桶筛选
  const handleClearBucketFilter = useCallback(() => {
    setFilter((prev) => clearBucketSelection(prev));
  }, []);

  // 点击方法排行行：填充 service / controller / method 并切换到 ERROR 级别
  const handleSelectRankingMethod = useCallback((item: MethodRankingItem) => {
    setFilter((prev) => applyMethodRankingDrilldown(prev, item));
  }, []);

  const triggerRetry = useCallback(() => {
    setRefreshTick((t) => t + 1);
  }, []);

  // 点击主日志列表行时打开右侧详情抽屉
  const handleSelectTableRow = useCallback(
    (index: number) => {
      if (index >= 0 && index < logs.length) {
        setSelectedLog(logs[index]);
      }
    },
    [logs],
  );

  // 计算当前选中日志在主日志列表中的高亮行索引
  const selectedRowIndex = selectedLog
    ? (() => {
        const idx = logs.findIndex((row) => isSameLogRecord(row, selectedLog));
        return idx >= 0 ? idx : null;
      })()
    : null;

  // 登录成功后进入控制台主页面并触发刷新
  const handleLoginSuccess = useCallback((user: AuthUser) => {
    setAuth({
      status: 'authenticated',
      user,
      notice: null,
    });
    setRefreshTick((t) => t + 1);
  }, []);

  // 退出登录并清理当前会话及页面敏感状态
  const handleLogout = useCallback(async () => {
    if (loggingOut) {
      return;
    }
    setLoggingOut(true);
    const nextState = await submitLogout();
    setLoggingOut(false);
    setSelectedLog(null);
    setAdminDrawerOpen(false);
    setChangePasswordOpen(false);
    setLogs([]);
    setHistogram(null);
    setRanking(null);
    setFacets(null);
    setAuth(nextState);
  }, [loggingOut]);

  const activeTimeRange = getEffectiveTimeRange(filter);

  // 首次检查会话状态时显示轻量加载过渡页
  if (auth.status === 'checking') {
    return (
      <div className="auth-loading-page">
        <div className="auth-loading-card">正在校验登录状态...</div>
      </div>
    );
  }

  // 未登录用户展示标准登录页面
  if (!isAuthenticated || !auth.user) {
    return (
      <LoginPage
        health={health}
        notice={auth.notice}
        onLoginSuccess={handleLoginSuccess}
      />
    );
  }

  return (
    <div className="console-app">
      <TopBar
        health={health}
        healthError={healthError}
        healthLoading={healthLoading}
        user={auth.user}
        loggingOut={loggingOut}
        onRefreshHealth={() => loadHealth()}
        onOpenAdminPanel={() => {
          if (auth.user?.role === 'admin') {
            setAdminDrawerOpen(true);
          }
        }}
        onOpenChangePassword={() => setChangePasswordOpen(true)}
        onLogout={handleLogout}
      />

      <main className="console-main">
        <FilterBar
          filter={filter}
          keywordDraft={keywordDraft}
          facets={facets}
          facetsLoading={facetsLoading}
          searching={logsLoading || histogramLoading}
          onKeywordDraftChange={setKeywordDraft}
          onPresetChange={handlePresetChange}
          onCustomTimeApply={handleCustomTimeApply}
          onCascadingChange={handleCascadingChange}
          onLevelChange={handleLevelChange}
          onSearchSubmit={handleSearchSubmit}
          onReset={handleReset}
        />

        <MetricsAndHistogram
          histogram={histogram}
          loading={histogramLoading}
          error={histogramError}
          bucketFilter={filter.bucketFilter}
          onSelectBuckets={handleSelectBuckets}
          onClearBucketFilter={handleClearBucketFilter}
          onRetry={triggerRetry}
        />

        <MethodRankingPanel
          ranking={ranking}
          loading={rankingLoading}
          error={rankingError}
          sortBy={rankingSortBy}
          activeFilter={filter}
          onSortChange={setRankingSortBy}
          onSelectMethod={handleSelectRankingMethod}
          onRetry={triggerRetry}
        />

        <LogTable
          items={logs}
          total={logsTotal}
          hasMore={logsHasMore}
          tookMs={logsTookMs}
          loading={logsLoading}
          loadingMore={logsLoadingMore}
          error={logsError}
          selectedIndex={selectedRowIndex}
          onSelectRow={handleSelectTableRow}
          onLoadMore={handleLoadMore}
          onRetry={triggerRetry}
        />
      </main>

      <LogDetailDrawer
        item={selectedLog}
        activeTimeRange={activeTimeRange}
        onClose={() => setSelectedLog(null)}
        onSelectLog={setSelectedLog}
      />

      {auth.user.role === 'admin' && (
        <AdminManagementDrawer
          open={adminDrawerOpen}
          currentUser={auth.user}
          onClose={() => setAdminDrawerOpen(false)}
          onCurrentSessionRevoked={() => {
            setAdminDrawerOpen(false);
            setChangePasswordOpen(false);
            setSelectedLog(null);
            setAuth((prev) => applyUnauthorizedReset(prev));
          }}
        />
      )}

      <ChangePasswordModal
        open={changePasswordOpen}
        user={auth.user}
        onClose={() => setChangePasswordOpen(false)}
      />
    </div>
  );
}
