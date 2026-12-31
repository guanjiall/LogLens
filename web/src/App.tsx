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
import { AdminManagementDrawer, type AdminTab } from './components/AdminManagementDrawer.tsx';
import { AlertRulesDrawer } from './components/AlertRulesDrawer.tsx';
import { ChangePasswordModal } from './components/ChangePasswordModal.tsx';
import { FilterBar } from './components/FilterBar.tsx';
import { IngestionHealthDrawer } from './components/IngestionHealthDrawer.tsx';
import { LogDetailDrawer } from './components/LogDetailDrawer.tsx';
import { LogTable, type LogActionFeedback } from './components/LogTable.tsx';
import { LoginPage } from './components/LoginPage.tsx';
import { MethodRankingPanel } from './components/MethodRankingPanel.tsx';
import { MetricsAndHistogram } from './components/MetricsAndHistogram.tsx';
import { SaveQueryModal } from './components/SaveQueryModal.tsx';
import { SavedQueriesDrawer } from './components/SavedQueriesDrawer.tsx';
import { StorageRetentionDrawer } from './components/StorageRetentionDrawer.tsx';
import { TopBar } from './components/TopBar.tsx';
import type {
  AuthUser,
  DataQualityPreset,
  DataQualityServiceItem,
  ExportFormat,
  FacetsResponse,
  FilterState,
  HealthResponse,
  HistogramResponse,
  LogItem,
  LogLevelFilter,
  MethodRankingItem,
  MethodRankingResponse,
  RankingSortBy,
  SavedQueryItem,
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
import { applyServiceHealthDrilldown } from './utils/dataQuality.ts';
import { executeCopyLogsQL, executeLogExport } from './utils/exportLogs.ts';
import {
  buildShareableFilterURL,
  buildShareableSearchParams,
  copyTextToClipboard,
  extractSavedQueryFilters,
  loadSavedQueries,
  parseShareableFilterSearch,
  savedQueryFiltersToFilterState,
  type ParsedShareableURLResult,
} from './utils/savedQueries.ts';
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

  // 首次加载时解析 URL 分享链接中的白名单安全筛选参数（未登录时也会跨登录流程完整保留）
  const initialParsedURLRef = useRef<ParsedShareableURLResult | null>(null);
  if (initialParsedURLRef.current === null) {
    const search = typeof window !== 'undefined' ? window.location.search : '';
    initialParsedURLRef.current = parseShareableFilterSearch(search);
  }

  // 共享筛选状态（直方图、方法排行、日志列表、分面下拉统一驱动）
  const [filter, setFilter] = useState<FilterState>(() => initialParsedURLRef.current!.filter);
  const [keywordDraft, setKeywordDraft] = useState(
    () => initialParsedURLRef.current!.filter.keyword,
  );
  const [rankingSortBy, setRankingSortBy] = useState<RankingSortBy>('error');
  const [refreshTick, setRefreshTick] = useState(0);

  // 已保存查询列表与弹窗/抽屉状态
  const [savedQueries, setSavedQueries] = useState<SavedQueryItem[]>([]);
  const [savedQueriesLoading, setSavedQueriesLoading] = useState(false);
  const [savedQueriesError, setSavedQueriesError] = useState<string | null>(null);
  const [saveQueryModalOpen, setSaveQueryModalOpen] = useState(false);
  const [savedQueriesDrawerOpen, setSavedQueriesDrawerOpen] = useState(false);
  const [savedActionNotice, setSavedActionNotice] = useState<string | null>(() =>
    initialParsedURLRef.current!.hasFilterParams ? '已从分享链接恢复筛选条件' : null,
  );
  const savedNoticeTimerRef = useRef<number | null>(null);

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

  // 日志导出（JSON/CSV）与复制安全 LogsQL 状态
  const [exportingFormat, setExportingFormat] = useState<ExportFormat | null>(null);
  const [copyingLogsQL, setCopyingLogsQL] = useState(false);
  const [logActionFeedback, setLogActionFeedback] = useState<LogActionFeedback | null>(null);
  const logFeedbackTimerRef = useRef<number | null>(null);

  // 当前正在右侧抽屉查看的日志记录（支持从主表格或链路日志标签页无缝切换）
  const [selectedLog, setSelectedLog] = useState<LogItem | null>(null);

  // 管理员控制台抽屉（用户管理/在线会话/审计日志）、采集健康抽屉、告警规则抽屉、存储与保留抽屉与个人修改密码弹窗开关状态
  const [adminDrawerOpen, setAdminDrawerOpen] = useState(false);
  const [adminDrawerTab, setAdminDrawerTab] = useState<AdminTab>('users');
  const [ingestionHealthOpen, setIngestionHealthOpen] = useState(false);
  const [alertRulesOpen, setAlertRulesOpen] = useState(false);
  const [storageRetentionOpen, setStorageRetentionOpen] = useState(false);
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

  // 若初始 URL 含有非白名单参数（如敏感或未知字段），立即清理地址栏并保留合法筛选参数
  useEffect(() => {
    const parsed = initialParsedURLRef.current;
    if (!parsed || !parsed.hasUnknownParams || typeof window === 'undefined') {
      return;
    }
    const cleanURL = `${window.location.pathname}${parsed.sanitizedSearch}`;
    window.history.replaceState(null, '', cleanURL);
  }, []);

  // 展示短暂的保存/分享操作提示
  const showSavedNotice = useCallback((message: string) => {
    setSavedActionNotice(message);
    if (savedNoticeTimerRef.current !== null) {
      window.clearTimeout(savedNoticeTimerRef.current);
    }
    savedNoticeTimerRef.current = window.setTimeout(() => {
      setSavedActionNotice(null);
      savedNoticeTimerRef.current = null;
    }, 3200);
  }, []);

  // 展示日志导出或复制 LogsQL 的反馈提示（告警与错误停留时间更长，便于用户阅读）
  const showLogActionFeedback = useCallback((feedback: LogActionFeedback) => {
    setLogActionFeedback(feedback);
    if (logFeedbackTimerRef.current !== null) {
      window.clearTimeout(logFeedbackTimerRef.current);
    }
    const timeoutMs = feedback.level === 'success' ? 4000 : 9000;
    logFeedbackTimerRef.current = window.setTimeout(() => {
      setLogActionFeedback(null);
      logFeedbackTimerRef.current = null;
    }, timeoutMs);
  }, []);

  // 组件卸载时清理提示定时器
  useEffect(() => {
    return () => {
      if (savedNoticeTimerRef.current !== null) {
        window.clearTimeout(savedNoticeTimerRef.current);
      }
      if (logFeedbackTimerRef.current !== null) {
        window.clearTimeout(logFeedbackTimerRef.current);
      }
    };
  }, []);

  // 注册全局 401 回调：任意受保护接口返回 401 时立即清理认证状态并回到登录页
  useEffect(() => {
    setUnauthorizedHandler(() => {
      setSelectedLog(null);
      setAdminDrawerOpen(false);
      setIngestionHealthOpen(false);
      setAlertRulesOpen(false);
      setChangePasswordOpen(false);
      setSaveQueryModalOpen(false);
      setSavedQueriesDrawerOpen(false);
      setSavedQueries([]);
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

  // 拉取当前认证用户的已保存查询列表
  const refreshSavedQueries = useCallback(async (signal?: AbortSignal) => {
    setSavedQueriesLoading(true);
    setSavedQueriesError(null);
    const result = await loadSavedQueries(undefined, signal);
    if (signal?.aborted) {
      return;
    }
    setSavedQueriesLoading(false);
    if (result.ok) {
      setSavedQueries(result.items);
    } else {
      setSavedQueriesError(result.error);
    }
  }, []);

  // 认证通过后自动加载当前用户的已保存查询
  useEffect(() => {
    if (!isAuthenticated) {
      return;
    }
    const controller = new AbortController();
    void refreshSavedQueries(controller.signal);
    return () => controller.abort();
  }, [isAuthenticated, refreshSavedQueries]);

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

  // 重置所有筛选条件至默认 24h，并清理地址栏查询参数
  const handleReset = useCallback(() => {
    setKeywordDraft('');
    setSelectedLog(null);
    setFilter(createDefaultFilterState());
    if (typeof window !== 'undefined' && window.location.search) {
      window.history.replaceState(null, '', window.location.pathname);
    }
  }, []);

  // 应用已保存查询：恢复全部筛选字段、同步地址栏分享参数并立即触发刷新
  const handleApplySavedQuery = useCallback(
    (item: SavedQueryItem) => {
      const restored = savedQueryFiltersToFilterState(item.filters);
      setFilter(restored);
      setKeywordDraft(restored.keyword);
      setSelectedLog(null);
      setRefreshTick((t) => t + 1);
      if (typeof window !== 'undefined') {
        const qs = buildShareableSearchParams(item.filters).toString();
        const nextURL = qs ? `${window.location.pathname}?${qs}` : window.location.pathname;
        window.history.replaceState(null, '', nextURL);
      }
      showSavedNotice(`已应用保存查询「${item.name}」`);
    },
    [showSavedNotice],
  );

  // 保存新查询成功后立即前置写入列表并提示用户
  const handleSavedQueryCreated = useCallback(
    (item: SavedQueryItem) => {
      setSavedQueries((prev) => [item, ...prev.filter((existing) => existing.id !== item.id)]);
      showSavedNotice(`已保存查询「${item.name}」`);
    },
    [showSavedNotice],
  );

  // 删除已保存查询成功后从本地列表移除
  const handleSavedQueryDeleted = useCallback((deletedId: number) => {
    setSavedQueries((prev) => prev.filter((item) => item.id !== deletedId));
  }, []);

  // 复制当前筛选条件对应的安全分享链接
  const handleCopyCurrentShareLink = useCallback(async () => {
    const currentFilters = extractSavedQueryFilters(filter, keywordDraft);
    const shareURL = buildShareableFilterURL(currentFilters);
    const ok = await copyTextToClipboard(shareURL);
    if (ok) {
      showSavedNotice('已复制分享链接（仅包含安全筛选条件）');
    } else {
      showSavedNotice('复制失败，请检查浏览器剪贴板权限');
    }
  }, [filter, keywordDraft, showSavedNotice]);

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

  // 点击采集健康表格中的服务行：关闭抽屉并下钻至该服务（及对应环境与时间范围）的日志检索视图
  const handleDrilldownServiceHealth = useCallback(
    (item: DataQualityServiceItem, preset: DataQualityPreset) => {
      setIngestionHealthOpen(false);
      setSelectedLog(null);
      setKeywordDraft('');
      setFilter((prev) => applyServiceHealthDrilldown(prev, item, preset));
      setRefreshTick((t) => t + 1);
    },
    [],
  );

  const triggerRetry = useCallback(() => {
    setRefreshTick((t) => t + 1);
  }, []);

  // 导出当前筛选条件对应的脱敏 JSON / CSV 日志文件
  const handleExportLogs = useCallback(
    async (format: ExportFormat) => {
      if (exportingFormat !== null) {
        return;
      }
      setExportingFormat(format);
      const outcome = await executeLogExport(filter, format, { keywordDraft });
      setExportingFormat(null);
      if (outcome.ok) {
        showLogActionFeedback({
          level: outcome.level,
          message: outcome.message,
        });
      } else if (!outcome.unauthorized) {
        showLogActionFeedback({
          level: 'error',
          message: `导出失败：${outcome.message}`,
        });
      }
    },
    [exportingFormat, filter, keywordDraft, showLogActionFeedback],
  );

  // 复制由后端安全构造器生成的当前筛选条件 LogsQL 查询语句
  const handleCopyLogsQL = useCallback(async () => {
    if (copyingLogsQL) {
      return;
    }
    setCopyingLogsQL(true);
    const outcome = await executeCopyLogsQL(filter, { keywordDraft });
    setCopyingLogsQL(false);
    if (outcome.ok) {
      showLogActionFeedback({
        level: 'success',
        message: outcome.message,
      });
    } else if (!outcome.unauthorized) {
      showLogActionFeedback({
        level: 'error',
        message: outcome.message,
      });
    }
  }, [copyingLogsQL, filter, keywordDraft, showLogActionFeedback]);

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
    setIngestionHealthOpen(false);
    setAlertRulesOpen(false);
    setStorageRetentionOpen(false);
    setChangePasswordOpen(false);
    setSaveQueryModalOpen(false);
    setSavedQueriesDrawerOpen(false);
    setSavedQueries([]);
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
        ingestionHealthOpen={ingestionHealthOpen}
        alertRulesOpen={alertRulesOpen}
        storageRetentionOpen={storageRetentionOpen}
        onRefreshHealth={() => loadHealth()}
        onOpenIngestionHealth={() => setIngestionHealthOpen((prev) => !prev)}
        onOpenAlertRules={() => setAlertRulesOpen((prev) => !prev)}
        onOpenStorageRetention={() => setStorageRetentionOpen((prev) => !prev)}
        onOpenAdminPanel={() => {
          if (auth.user?.role === 'admin') {
            setAdminDrawerTab('users');
            setAdminDrawerOpen(true);
          }
        }}
        onOpenAuditLogs={() => {
          if (auth.user?.role === 'admin') {
            setAdminDrawerTab('audit');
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
          savedQueriesCount={savedQueries.length}
          savedActionNotice={savedActionNotice}
          onKeywordDraftChange={setKeywordDraft}
          onPresetChange={handlePresetChange}
          onCustomTimeApply={handleCustomTimeApply}
          onCascadingChange={handleCascadingChange}
          onLevelChange={handleLevelChange}
          onSearchSubmit={handleSearchSubmit}
          onReset={handleReset}
          onOpenSaveQuery={() => setSaveQueryModalOpen(true)}
          onOpenSavedQueries={() => {
            setSavedQueriesDrawerOpen(true);
            void refreshSavedQueries();
          }}
          onCopyShareLink={() => void handleCopyCurrentShareLink()}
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
          exportingFormat={exportingFormat}
          copyingLogsQL={copyingLogsQL}
          actionFeedback={logActionFeedback}
          onSelectRow={handleSelectTableRow}
          onLoadMore={handleLoadMore}
          onRetry={triggerRetry}
          onExportLogs={(format) => void handleExportLogs(format)}
          onCopyLogsQL={() => void handleCopyLogsQL()}
          onDismissFeedback={() => setLogActionFeedback(null)}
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
          initialTab={adminDrawerTab}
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

      <IngestionHealthDrawer
        open={ingestionHealthOpen}
        initialEnv={filter.env}
        availableEnvs={(facets?.environments ?? []).map((e) => e.value)}
        onClose={() => setIngestionHealthOpen(false)}
        onDrilldownService={handleDrilldownServiceHealth}
      />

      <AlertRulesDrawer
        open={alertRulesOpen}
        currentUser={auth.user}
        initialEnv={filter.env}
        initialService={filter.service}
        availableServices={(facets?.services ?? []).map((s) => s.value)}
        availableEnvs={(facets?.environments ?? []).map((e) => e.value)}
        onClose={() => setAlertRulesOpen(false)}
      />

      <StorageRetentionDrawer
        open={storageRetentionOpen}
        onClose={() => setStorageRetentionOpen(false)}
      />

      <ChangePasswordModal
        open={changePasswordOpen}
        user={auth.user}
        onClose={() => setChangePasswordOpen(false)}
      />

      <SaveQueryModal
        open={saveQueryModalOpen}
        filters={extractSavedQueryFilters(filter, keywordDraft)}
        onClose={() => setSaveQueryModalOpen(false)}
        onSaved={handleSavedQueryCreated}
      />

      <SavedQueriesDrawer
        open={savedQueriesDrawerOpen}
        items={savedQueries}
        loading={savedQueriesLoading}
        error={savedQueriesError}
        onClose={() => setSavedQueriesDrawerOpen(false)}
        onRefresh={() => void refreshSavedQueries()}
        onOpenSaveModal={() => {
          setSavedQueriesDrawerOpen(false);
          setSaveQueryModalOpen(true);
        }}
        onApply={handleApplySavedQuery}
        onDeleted={handleSavedQueryDeleted}
      />
    </div>
  );
}
