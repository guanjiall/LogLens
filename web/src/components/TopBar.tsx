// 顶部管理栏组件：展示 LogLens 品牌、后端运行环境与健康状态（GET /api/health）以及当前认证用户与退出登录操作

import type { AuthUser, HealthResponse } from '../types/api.ts';
import { formatRoleLabel } from '../utils/auth.ts';

interface TopBarProps {
  health: HealthResponse | null;
  healthError: string | null;
  healthLoading: boolean;
  user: AuthUser;
  loggingOut: boolean;
  onRefreshHealth: () => void;
  onLogout: () => void;
}

export function TopBar({
  health,
  healthError,
  healthLoading,
  user,
  loggingOut,
  onRefreshHealth,
  onLogout,
}: TopBarProps) {
  const isHealthy = health?.status === 'ok' && !healthError;
  const runtimeEnv = health?.env || 'development';
  const avatarInitial = (user.username.trim()[0] || 'U').toUpperCase();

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

        {/* 当前已认证用户信息（用户名 + 角色） */}
        <div
          className="topbar-chip user-badge"
          title={`当前登录用户：${user.username}（${formatRoleLabel(user.role)}）`}
        >
          <span className="user-avatar" aria-hidden="true">{avatarInitial}</span>
          <span className="user-name">{user.username}</span>
          <span className={`user-role-tag role-${user.role}`}>{user.role}</span>
        </div>

        {/* 退出登录按钮 */}
        <button
          type="button"
          className="topbar-chip logout-btn"
          onClick={onLogout}
          disabled={loggingOut}
          title="退出当前登录会话"
        >
          {loggingOut ? '退出中...' : '退出登录'}
        </button>
      </div>
    </header>
  );
}
