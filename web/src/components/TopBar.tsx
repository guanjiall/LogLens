// 顶部管理栏组件：展示 LogLens 品牌、后端运行环境与健康状态（GET /api/health）、用户菜单（用户管理/审计日志/修改密码）与退出登录操作

import { useEffect, useRef, useState } from 'react';
import type { AuthUser, HealthResponse } from '../types/api.ts';
import { canAccessAuditLogs } from '../utils/auditLogs.ts';
import { formatRoleLabel } from '../utils/auth.ts';

interface TopBarProps {
  health: HealthResponse | null;
  healthError: string | null;
  healthLoading: boolean;
  user: AuthUser;
  loggingOut: boolean;
  ingestionHealthOpen: boolean;
  alertRulesOpen: boolean;
  storageRetentionOpen: boolean;
  onRefreshHealth: () => void;
  onOpenIngestionHealth: () => void;
  onOpenAlertRules: () => void;
  onOpenStorageRetention: () => void;
  onOpenAdminPanel: () => void;
  onOpenAuditLogs: () => void;
  onOpenChangePassword: () => void;
  onLogout: () => void;
}

export function TopBar({
  health,
  healthError,
  healthLoading,
  user,
  loggingOut,
  ingestionHealthOpen,
  alertRulesOpen,
  storageRetentionOpen,
  onRefreshHealth,
  onOpenIngestionHealth,
  onOpenAlertRules,
  onOpenStorageRetention,
  onOpenAdminPanel,
  onOpenAuditLogs,
  onOpenChangePassword,
  onLogout,
}: TopBarProps) {
  const [menuOpen, setMenuOpen] = useState(false);
  const menuContainerRef = useRef<HTMLDivElement | null>(null);

  const isHealthy = health?.status === 'ok' && !healthError;
  const runtimeEnv = health?.env || 'development';
  const avatarInitial = (user.username.trim()[0] || 'U').toUpperCase();
  const isAdmin = canAccessAuditLogs(user);

  // 点击菜单外部或按下 Escape 时自动收起用户下拉菜单
  useEffect(() => {
    if (!menuOpen) {
      return;
    }
    const handlePointerDown = (event: MouseEvent) => {
      if (
        menuContainerRef.current &&
        !menuContainerRef.current.contains(event.target as Node)
      ) {
        setMenuOpen(false);
      }
    };
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setMenuOpen(false);
      }
    };
    document.addEventListener('mousedown', handlePointerDown);
    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('mousedown', handlePointerDown);
      document.removeEventListener('keydown', handleKeyDown);
    };
  }, [menuOpen]);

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
        {/* 采集健康与数据质量入口按钮（viewer 与 admin 均可访问） */}
        <button
          type="button"
          className={`topbar-chip dq-nav-btn ${ingestionHealthOpen ? 'active' : ''}`}
          onClick={onOpenIngestionHealth}
          aria-pressed={ingestionHealthOpen}
          title="查看各服务日志采集活跃度、ERROR 率与字段完整性"
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path
              d="M3 12H7L10 5L14 19L17 12H21"
              stroke="currentColor"
              strokeWidth="2.1"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
          <span>采集健康</span>
        </button>

        {/* 告警规则与告警历史入口按钮（viewer 只读，admin 可管理） */}
        <button
          type="button"
          className={`topbar-chip alert-nav-btn ${alertRulesOpen ? 'active' : ''}`}
          onClick={onOpenAlertRules}
          aria-pressed={alertRulesOpen}
          title="查看与管理告警规则、测试 Webhook 推送及告警历史"
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <path
              d="M18 8A6 6 0 0 0 6 8C6 15 3 17 3 17H21C21 17 18 15 18 8Z"
              stroke="currentColor"
              strokeWidth="2"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
            <path
              d="M13.73 21A2 2 0 0 1 10.27 21"
              stroke="currentColor"
              strokeWidth="2"
              strokeLinecap="round"
              strokeLinejoin="round"
            />
          </svg>
          <span>告警规则</span>
        </button>

        {/* 存储用量与保留策略只读入口按钮（viewer 与 admin 均可访问） */}
        <button
          type="button"
          className={`topbar-chip storage-nav-btn ${storageRetentionOpen ? 'active' : ''}`}
          onClick={onOpenStorageRetention}
          aria-pressed={storageRetentionOpen}
          title="只读查看存储用量、按服务占比、按天趋势与保留策略说明"
        >
          <svg width="14" height="14" viewBox="0 0 24 24" fill="none" aria-hidden="true">
            <ellipse cx="12" cy="6" rx="7" ry="3" stroke="currentColor" strokeWidth="2" />
            <path d="M5 6V12C5 13.66 8.13 15 12 15C15.87 15 19 13.66 19 12V6" stroke="currentColor" strokeWidth="2" />
            <path d="M5 12V18C5 19.66 8.13 21 12 21C15.87 21 19 19.66 19 18V12" stroke="currentColor" strokeWidth="2" />
          </svg>
          <span>存储与保留</span>
        </button>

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

        {/* 当前已认证用户菜单入口（包含管理员用户管理、修改密码与退出登录） */}
        <div className="topbar-user-menu" ref={menuContainerRef}>
          <button
            type="button"
            className={`topbar-chip user-badge user-menu-trigger ${menuOpen ? 'open' : ''}`}
            onClick={() => setMenuOpen((prev) => !prev)}
            aria-haspopup="menu"
            aria-expanded={menuOpen}
            title={`当前登录用户：${user.username}（${formatRoleLabel(user.role)}），点击展开账号菜单`}
          >
            <span className="user-avatar" aria-hidden="true">{avatarInitial}</span>
            <span className="user-name">{user.username}</span>
            <span className={`user-role-tag role-${user.role}`}>{user.role}</span>
            <span className="user-menu-caret" aria-hidden="true">▾</span>
          </button>

          {menuOpen && (
            <div className="user-dropdown-panel" role="menu" aria-label="账号与权限菜单">
              <div className="user-dropdown-header">
                <div className="user-dropdown-name mono">{user.username}</div>
                <div className="user-dropdown-role">
                  {user.display_name && user.display_name !== user.username
                    ? `${user.display_name} · `
                    : ''}
                  {formatRoleLabel(user.role)}
                </div>
              </div>

              {isAdmin && (
                <>
                  <button
                    type="button"
                    className="user-dropdown-item"
                    role="menuitem"
                    onClick={() => {
                      setMenuOpen(false);
                      onOpenAdminPanel();
                    }}
                  >
                    <span>用户与会话管理</span>
                    <span className="dropdown-item-badge">Admin</span>
                  </button>
                  <button
                    type="button"
                    className="user-dropdown-item"
                    role="menuitem"
                    onClick={() => {
                      setMenuOpen(false);
                      onOpenAuditLogs();
                    }}
                  >
                    <span>审计日志</span>
                    <span className="dropdown-item-badge">Admin</span>
                  </button>
                </>
              )}

              <button
                type="button"
                className="user-dropdown-item"
                role="menuitem"
                onClick={() => {
                  setMenuOpen(false);
                  onOpenChangePassword();
                }}
              >
                <span>修改密码</span>
              </button>

              <div className="user-dropdown-divider" />

              <button
                type="button"
                className="user-dropdown-item danger"
                role="menuitem"
                disabled={loggingOut}
                onClick={() => {
                  setMenuOpen(false);
                  onLogout();
                }}
              >
                <span>{loggingOut ? '退出中...' : '退出登录'}</span>
              </button>
            </div>
          )}
        </div>

        {/* 快捷退出登录按钮 */}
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
