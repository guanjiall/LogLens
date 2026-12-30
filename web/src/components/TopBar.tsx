// 顶部管理栏组件：展示 LogLens 品牌、后端运行环境与健康状态（GET /api/health）以及本地用户标识

import type { HealthResponse } from '../types/api.ts';

interface TopBarProps {
  health: HealthResponse | null;
  healthError: string | null;
  healthLoading: boolean;
  onRefreshHealth: () => void;
}

export function TopBar({
  health,
  healthError,
  healthLoading,
  onRefreshHealth,
}: TopBarProps) {
  const isHealthy = health?.status === 'ok' && !healthError;
  const runtimeEnv = health?.env || 'development';

  return (
    <header className="topbar" role="banner">
      <div className="topbar-left">
        <div className="brand-mark" aria-hidden="true">
          <svg width="18" height="18" viewBox="0 0 24 24" fill="none">
            <circle cx="10.5" cy="10.5" r="6.5" stroke="currentColor" strokeWidth="2.2" />
            <path d="M15.5 15.5L20.5 20.5" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" />
            <path d="M8 10.5H13" stroke="#38bdf8" strokeWidth="2" strokeLinecap="round" />
          </svg>
        </div>
        <span className="brand-title">LogLens</span>
        <span className="brand-subtitle">日志检索控制台</span>
      </div>

      <div className="topbar-right">
        {/* 运行环境标识 */}
        <div className="topbar-chip topbar-env" title="当前后端运行环境（来自 GET /api/health）">
          <span className="chip-label">ENV</span>
          <span className="chip-value">{runtimeEnv}</span>
        </div>

        {/* 后端健康状态指示器 */}
        <button
          type="button"
          className={`topbar-chip health-chip ${isHealthy ? 'ok' : healthError ? 'err' : 'loading'}`}
          onClick={onRefreshHealth}
          title={
            isHealthy
              ? `后端服务正常 (${health?.service} ${health?.version})，点击重新检测`
              : healthError
                ? `健康检查失败：${healthError}，点击重试`
                : '正在检测 /api/health...'
          }
        >
          <span className="health-dot" aria-hidden="true" />
          <span>
            {healthLoading && !health
              ? '检测中...'
              : isHealthy
                ? `后端正常 · ${health?.version}`
                : '后端异常'}
          </span>
        </button>

        {/* 简洁的本地用户入口徽章（不做多余占位导航标签） */}
        <div className="topbar-chip user-badge" title="当前本地访问身份">
          <span className="user-avatar" aria-hidden="true">L</span>
          <span className="user-name">local-viewer</span>
        </div>
      </div>
    </header>
  );
}
