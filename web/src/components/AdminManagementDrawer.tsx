// 管理员用户、在线会话与审计日志管理抽屉（仅 admin 角色可访问）

import { useCallback, useEffect, useState, type FormEvent } from 'react';
import type { AdminSessionItem, AuthRole, AuthUser } from '../types/api.ts';
import {
  formatAdminTimestamp,
  kickAdminSession,
  kickAllUserSessions,
  loadAdminSessions,
  loadAdminUsers,
  submitCreateUser,
  submitResetUserPassword,
  summarizeUserAgent,
  toggleUserStatus,
} from '../utils/admin.ts';
import { formatRoleLabel } from '../utils/auth.ts';
import { AuditLogsPanel } from './AuditLogsPanel.tsx';

export type AdminTab = 'users' | 'sessions' | 'audit';

interface AdminManagementDrawerProps {
  open: boolean;
  initialTab?: AdminTab;
  currentUser: AuthUser;
  onClose: () => void;
  onCurrentSessionRevoked: () => void;
}

export function AdminManagementDrawer({
  open,
  initialTab = 'users',
  currentUser,
  onClose,
  onCurrentSessionRevoked,
}: AdminManagementDrawerProps) {
  const [activeTab, setActiveTab] = useState<AdminTab>(initialTab);
  const [auditTotal, setAuditTotal] = useState<number | null>(null);

  // 用户列表状态
  const [users, setUsers] = useState<AuthUser[]>([]);
  const [usersLoading, setUsersLoading] = useState(false);
  const [usersError, setUsersError] = useState<string | null>(null);

  // 在线会话状态
  const [sessions, setSessions] = useState<AdminSessionItem[]>([]);
  const [sessionsLoading, setSessionsLoading] = useState(false);
  const [sessionsError, setSessionsError] = useState<string | null>(null);

  // 操作反馈提示
  const [actionSuccess, setActionSuccess] = useState<string | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [busyUserId, setBusyUserId] = useState<number | null>(null);
  const [busySessionId, setBusySessionId] = useState<number | null>(null);

  // 新建用户表单状态
  const [showCreateForm, setShowCreateForm] = useState(false);
  const [newUsername, setNewUsername] = useState('');
  const [newDisplayName, setNewDisplayName] = useState('');
  const [newRole, setNewRole] = useState<AuthRole>('viewer');
  const [newPassword, setNewPassword] = useState('');
  const [creating, setCreating] = useState(false);

  // 重置他人密码子弹窗状态
  const [resetTarget, setResetTarget] = useState<AuthUser | null>(null);
  const [resetNewPassword, setResetNewPassword] = useState('');
  const [resetConfirmPassword, setResetConfirmPassword] = useState('');
  const [resetting, setResetting] = useState(false);
  const [resetError, setResetError] = useState<string | null>(null);

  const refreshUsers = useCallback(async () => {
    setUsersLoading(true);
    setUsersError(null);
    const result = await loadAdminUsers();
    setUsersLoading(false);
    if (result.ok) {
      setUsers(result.users);
    } else {
      setUsersError(result.error);
    }
  }, []);

  const refreshSessions = useCallback(async () => {
    setSessionsLoading(true);
    setSessionsError(null);
    const result = await loadAdminSessions();
    setSessionsLoading(false);
    if (result.ok) {
      setSessions(result.sessions);
    } else {
      setSessionsError(result.error);
    }
  }, []);

  // 打开抽屉时同步目标页签并加载用户列表与在线会话
  useEffect(() => {
    if (!open) {
      return;
    }
    setActiveTab(initialTab);
    setActionError(null);
    setActionSuccess(null);
    void refreshUsers();
    void refreshSessions();
  }, [open, initialTab, refreshUsers, refreshSessions]);

  // 按 Escape 关闭子弹窗或抽屉
  useEffect(() => {
    if (!open) {
      return;
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') {
        return;
      }
      if (resetTarget) {
        setResetTarget(null);
      } else {
        onClose();
      }
    };
    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [open, resetTarget, onClose]);

  if (!open) {
    return null;
  }

  // 创建新用户提交处理
  const handleCreateSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (creating) {
      return;
    }
    setActionError(null);
    setActionSuccess(null);
    setCreating(true);
    const result = await submitCreateUser({
      username: newUsername,
      display_name: newDisplayName,
      password: newPassword,
      role: newRole,
      enabled: true,
    });
    setCreating(false);
    if (!result.ok) {
      setActionError(result.error);
      return;
    }
    setActionSuccess(`已成功创建用户 ${result.user.username}（${formatRoleLabel(result.user.role)}）`);
    setNewUsername('');
    setNewDisplayName('');
    setNewPassword('');
    setNewRole('viewer');
    setShowCreateForm(false);
    void refreshUsers();
  };

  // 启用或禁用用户
  const handleToggleEnabled = async (target: AuthUser) => {
    if (busyUserId !== null) {
      return;
    }
    setActionError(null);
    setActionSuccess(null);
    setBusyUserId(target.id);
    const nextEnabled = !target.enabled;
    const result = await toggleUserStatus(target, currentUser.id, nextEnabled);
    setBusyUserId(null);
    if (!result.ok) {
      setActionError(result.error);
      return;
    }
    setUsers((prev) => prev.map((u) => (u.id === result.user.id ? result.user : u)));
    if (nextEnabled) {
      setActionSuccess(`已重新启用用户 ${target.username}`);
    } else {
      setActionSuccess(
        `已禁用用户 ${target.username}${result.revokedSessions > 0 ? `，并强制下线 ${result.revokedSessions} 个活跃会话` : ''}`,
      );
      void refreshSessions();
    }
  };

  // 清理指定用户全部会话
  const handleKickUserAllSessions = async (target: AuthUser) => {
    if (busyUserId !== null) {
      return;
    }
    setActionError(null);
    setActionSuccess(null);
    setBusyUserId(target.id);
    const result = await kickAllUserSessions(target.id);
    setBusyUserId(null);
    if (!result.ok) {
      setActionError(result.error);
      return;
    }
    if (result.revokedCurrent) {
      onCurrentSessionRevoked();
      return;
    }
    setActionSuccess(`已下线用户 ${target.username} 的 ${result.revokedSessions} 个在线会话`);
    void refreshSessions();
  };

  // 提交重置他人密码
  const handleResetPasswordSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!resetTarget || resetting) {
      return;
    }
    setResetError(null);
    setResetting(true);
    const result = await submitResetUserPassword(
      resetTarget.id,
      currentUser.id,
      resetNewPassword,
      resetConfirmPassword,
    );
    setResetting(false);
    if (!result.ok) {
      setResetError(result.error);
      return;
    }
    setUsers((prev) => prev.map((u) => (u.id === result.user.id ? result.user : u)));
    setActionSuccess(
      `已重置用户 ${resetTarget.username} 的密码${result.revokedSessions > 0 ? `，并失效 ${result.revokedSessions} 个在线会话` : ''}`,
    );
    setResetTarget(null);
    setResetNewPassword('');
    setResetConfirmPassword('');
    void refreshSessions();
  };

  // 踢下线单个会话
  const handleKickSession = async (session: AdminSessionItem) => {
    if (busySessionId !== null) {
      return;
    }
    setActionError(null);
    setActionSuccess(null);
    setBusySessionId(session.id);
    const result = await kickAdminSession(session.id);
    setBusySessionId(null);
    if (!result.ok) {
      setActionError(result.error);
      return;
    }
    if (result.revokedCurrent) {
      onCurrentSessionRevoked();
      return;
    }
    setSessions((prev) => prev.filter((item) => item.id !== session.id));
    setActionSuccess(`已将用户 ${session.username} 的会话 ${session.session_prefix} 强制下线`);
  };

  return (
    <div
      className="drawer-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="用户与会话管理"
      onClick={(event) => {
        if (event.target === event.currentTarget) {
          onClose();
        }
      }}
    >
      <div className="detail-drawer admin-drawer">
        {/* 抽屉顶部标题栏 */}
        <div className="drawer-header">
          <div className="drawer-title-row">
            <span className="drawer-title">管理控制台</span>
            <span className="drawer-env-pill">Admin Console</span>
          </div>
          <button
            type="button"
            className="drawer-close-btn"
            onClick={onClose}
            aria-label="关闭管理控制台"
            title="关闭 (Esc)"
          >
            ✕
          </button>
        </div>

        {/* 抽屉内部功能标签页 */}
        <div className="admin-drawer-tabs" role="tablist" aria-label="管理员功能切换">
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'users'}
            className={`admin-tab-btn ${activeTab === 'users' ? 'active' : ''}`}
            onClick={() => setActiveTab('users')}
          >
            用户管理
            <span className="admin-tab-count">{users.length}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'sessions'}
            className={`admin-tab-btn ${activeTab === 'sessions' ? 'active' : ''}`}
            onClick={() => setActiveTab('sessions')}
          >
            在线会话
            <span className="admin-tab-count">{sessions.length}</span>
          </button>
          <button
            type="button"
            role="tab"
            aria-selected={activeTab === 'audit'}
            className={`admin-tab-btn ${activeTab === 'audit' ? 'active' : ''}`}
            onClick={() => setActiveTab('audit')}
          >
            审计日志
            {auditTotal !== null && <span className="admin-tab-count">{auditTotal}</span>}
          </button>
        </div>

        {/* 全局操作反馈横幅 */}
        {actionSuccess && (
          <div className="admin-banner success" role="status">
            <span>{actionSuccess}</span>
            <button
              type="button"
              className="banner-dismiss-btn"
              onClick={() => setActionSuccess(null)}
              aria-label="关闭提示"
            >
              ✕
            </button>
          </div>
        )}
        {actionError && (
          <div className="admin-banner error" role="alert">
            <span>{actionError}</span>
            <button
              type="button"
              className="banner-dismiss-btn"
              onClick={() => setActionError(null)}
              aria-label="关闭错误提示"
            >
              ✕
            </button>
          </div>
        )}

        {/* 抽屉主体内容区 */}
        <div className="admin-drawer-body">
          {activeTab === 'users' ? (
            <div className="admin-section">
              <div className="admin-toolbar">
                <div className="admin-toolbar-meta">
                  共 <strong>{users.length}</strong> 个本地账号（密码均以 bcrypt 单向哈希存储）
                </div>
                <div className="admin-toolbar-actions">
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => void refreshUsers()}
                    disabled={usersLoading}
                  >
                    {usersLoading ? '刷新中...' : '刷新列表'}
                  </button>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    onClick={() => {
                      setActionError(null);
                      setShowCreateForm((prev) => !prev);
                    }}
                  >
                    {showCreateForm ? '收起表单' : '+ 新建用户'}
                  </button>
                </div>
              </div>

              {/* 新建用户内联表单卡片 */}
              {showCreateForm && (
                <form className="admin-create-card" onSubmit={handleCreateSubmit} noValidate>
                  <div className="admin-create-header">
                    <span className="admin-create-title">创建新用户</span>
                    <span className="admin-create-hint">
                      密码至少 8 位且需同时包含字母和数字
                    </span>
                  </div>
                  <div className="admin-create-grid">
                    <label className="admin-form-field">
                      <span>用户名 *</span>
                      <input
                        type="text"
                        className="admin-input mono"
                        placeholder="如 dev-viewer"
                        value={newUsername}
                        onChange={(e) => setNewUsername(e.target.value)}
                        disabled={creating}
                        required
                      />
                    </label>
                    <label className="admin-form-field">
                      <span>显示名称</span>
                      <input
                        type="text"
                        className="admin-input"
                        placeholder="可选，默认同用户名"
                        value={newDisplayName}
                        onChange={(e) => setNewDisplayName(e.target.value)}
                        disabled={creating}
                      />
                    </label>
                    <label className="admin-form-field">
                      <span>角色 *</span>
                      <select
                        className="admin-input"
                        value={newRole}
                        onChange={(e) => setNewRole(e.target.value as AuthRole)}
                        disabled={creating}
                      >
                        <option value="viewer">viewer（只读查看）</option>
                        <option value="admin">admin（管理员）</option>
                      </select>
                    </label>
                    <label className="admin-form-field">
                      <span>初始密码 *</span>
                      <input
                        type="password"
                        className="admin-input"
                        placeholder="至少 8 位含字母与数字"
                        value={newPassword}
                        onChange={(e) => setNewPassword(e.target.value)}
                        disabled={creating}
                        autoComplete="new-password"
                        required
                      />
                    </label>
                  </div>
                  <div className="admin-create-footer">
                    <button
                      type="button"
                      className="btn btn-secondary btn-sm"
                      onClick={() => setShowCreateForm(false)}
                      disabled={creating}
                    >
                      取消
                    </button>
                    <button type="submit" className="btn btn-primary btn-sm" disabled={creating}>
                      {creating ? '创建中...' : '确认创建'}
                    </button>
                  </div>
                </form>
              )}

              {usersError ? (
                <div className="admin-empty-box error">
                  <span>{usersError}</span>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => void refreshUsers()}
                  >
                    重试
                  </button>
                </div>
              ) : (
                <div className="admin-table-card">
                  <table className="admin-table admin-mgmt-table">
                    <thead>
                      <tr>
                        <th>用户名</th>
                        <th>角色</th>
                        <th>状态</th>
                        <th>创建时间</th>
                        <th>最近登录</th>
                        <th className="col-actions">操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {users.length === 0 ? (
                        <tr>
                          <td colSpan={6} className="admin-table-empty">
                            {usersLoading ? '正在加载用户列表...' : '暂无用户记录'}
                          </td>
                        </tr>
                      ) : (
                        users.map((u) => {
                          const isSelf = u.id === currentUser.id;
                          const isBusy = busyUserId === u.id;
                          return (
                            <tr key={u.id}>
                              <td>
                                <div className="admin-user-cell">
                                  <span className="mono admin-username-text">{u.username}</span>
                                  {isSelf && <span className="current-pill">当前账号</span>}
                                </div>
                                {u.display_name && u.display_name !== u.username && (
                                  <div className="admin-subtext">{u.display_name}</div>
                                )}
                              </td>
                              <td>
                                <span className={`role-pill role-pill-${u.role}`}>
                                  {u.role} · {formatRoleLabel(u.role)}
                                </span>
                              </td>
                              <td>
                                <span
                                  className={`status-pill ${u.enabled ? 'status-enabled' : 'status-disabled'}`}
                                >
                                  {u.enabled ? '已启用' : '已禁用'}
                                </span>
                              </td>
                              <td className="mono admin-time-cell">
                                {formatAdminTimestamp(u.created_at)}
                              </td>
                              <td className="mono admin-time-cell">
                                {formatAdminTimestamp(u.last_login_at)}
                              </td>
                              <td className="col-actions">
                                <div className="admin-row-actions">
                                  <button
                                    type="button"
                                    className={`btn btn-sm ${u.enabled ? 'btn-danger-outline' : 'btn-secondary'}`}
                                    disabled={isSelf || isBusy}
                                    title={
                                      isSelf
                                        ? '不能禁用当前登录的管理员账号'
                                        : u.enabled
                                          ? '禁用账号并立即踢下线其所有会话'
                                          : '重新启用该账号'
                                    }
                                    onClick={() => void handleToggleEnabled(u)}
                                  >
                                    {isBusy ? '处理中...' : u.enabled ? '禁用' : '启用'}
                                  </button>
                                  <button
                                    type="button"
                                    className="btn btn-secondary btn-sm"
                                    disabled={isSelf || isBusy}
                                    title={
                                      isSelf
                                        ? '修改本人密码请从右上角菜单选择「修改密码」'
                                        : '重置该用户密码并立即失效其全部会话'
                                    }
                                    onClick={() => {
                                      setResetTarget(u);
                                      setResetNewPassword('');
                                      setResetConfirmPassword('');
                                      setResetError(null);
                                    }}
                                  >
                                    重置密码
                                  </button>
                                  <button
                                    type="button"
                                    className="btn btn-secondary btn-sm"
                                    disabled={isSelf || isBusy}
                                    title={
                                      isSelf
                                        ? '如需退出当前登录请点击顶部「退出登录」'
                                        : '强制该用户所有在线会话下线'
                                    }
                                    onClick={() => void handleKickUserAllSessions(u)}
                                  >
                                    全部下线
                                  </button>
                                </div>
                              </td>
                            </tr>
                          );
                        })
                      )}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          ) : activeTab === 'sessions' ? (
            <div className="admin-section">
              <div className="admin-toolbar">
                <div className="admin-toolbar-meta">
                  当前共有 <strong>{sessions.length}</strong> 个活跃登录会话（仅展示脱敏会话标识，不暴露任何令牌哈希）
                </div>
                <div className="admin-toolbar-actions">
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => void refreshSessions()}
                    disabled={sessionsLoading}
                  >
                    {sessionsLoading ? '刷新中...' : '刷新会话'}
                  </button>
                </div>
              </div>

              {sessionsError ? (
                <div className="admin-empty-box error">
                  <span>{sessionsError}</span>
                  <button
                    type="button"
                    className="btn btn-secondary btn-sm"
                    onClick={() => void refreshSessions()}
                  >
                    重试
                  </button>
                </div>
              ) : (
                <div className="admin-table-card">
                  <table className="admin-table admin-mgmt-table">
                    <thead>
                      <tr>
                        <th>用户</th>
                        <th>会话标识</th>
                        <th>来源 IP / 客户端</th>
                        <th>创建时间</th>
                        <th>过期时间</th>
                        <th className="col-actions">操作</th>
                      </tr>
                    </thead>
                    <tbody>
                      {sessions.length === 0 ? (
                        <tr>
                          <td colSpan={6} className="admin-table-empty">
                            {sessionsLoading ? '正在加载在线会话...' : '暂无活跃会话'}
                          </td>
                        </tr>
                      ) : (
                        sessions.map((sess) => {
                          const isBusy = busySessionId === sess.id;
                          return (
                            <tr key={sess.id} className={sess.is_current ? 'row-active' : ''}>
                              <td>
                                <div className="admin-user-cell">
                                  <span className="mono admin-username-text">{sess.username}</span>
                                  <span className={`role-pill role-pill-${sess.role}`}>
                                    {sess.role}
                                  </span>
                                  {sess.is_current && (
                                    <span className="current-pill">当前会话</span>
                                  )}
                                </div>
                              </td>
                              <td>
                                <span className="session-prefix-tag mono">
                                  {sess.session_prefix}
                                </span>
                              </td>
                              <td>
                                <div className="mono admin-ip-text">{sess.ip || '—'}</div>
                                <div className="admin-subtext" title={sess.user_agent || ''}>
                                  {summarizeUserAgent(sess.user_agent)}
                                </div>
                              </td>
                              <td className="mono admin-time-cell">
                                {formatAdminTimestamp(sess.created_at)}
                              </td>
                              <td className="mono admin-time-cell">
                                {formatAdminTimestamp(sess.expires_at)}
                              </td>
                              <td className="col-actions">
                                <button
                                  type="button"
                                  className="btn btn-danger-outline btn-sm"
                                  disabled={isBusy}
                                  onClick={() => void handleKickSession(sess)}
                                  title={
                                    sess.is_current
                                      ? '踢下线当前会话将立即退出登录'
                                      : '强制该会话立即失效'
                                  }
                                >
                                  {isBusy ? '处理中...' : '强制下线'}
                                </button>
                              </td>
                            </tr>
                          );
                        })
                      )}
                    </tbody>
                  </table>
                </div>
              )}
            </div>
          ) : (
            <AuditLogsPanel
              open={open}
              active={activeTab === 'audit'}
              onTotalChange={setAuditTotal}
            />
          )}
        </div>

        {/* 重置他人密码子弹窗 */}
        {resetTarget && (
          <div
            className="modal-backdrop sub-modal-backdrop"
            role="dialog"
            aria-modal="true"
            aria-label={`重置用户 ${resetTarget.username} 密码`}
            onClick={(event) => {
              if (event.target === event.currentTarget && !resetting) {
                setResetTarget(null);
              }
            }}
          >
            <div className="modal-card">
              <div className="modal-header">
                <h3 className="modal-title">
                  重置密码 · <span className="mono">{resetTarget.username}</span>
                </h3>
                <button
                  type="button"
                  className="drawer-close-btn"
                  onClick={() => setResetTarget(null)}
                  disabled={resetting}
                  aria-label="关闭重置密码弹窗"
                >
                  ✕
                </button>
              </div>
              <form className="modal-form" onSubmit={handleResetPasswordSubmit} noValidate>
                <div className="modal-warning">
                  重置密码后，该用户当前所有在线会话将立即失效并需使用新密码重新登录。
                </div>
                {resetError && (
                  <div className="login-alert" role="alert">
                    {resetError}
                  </div>
                )}
                <label className="login-field">
                  <span className="login-label">新密码</span>
                  <input
                    type="password"
                    className="login-input"
                    placeholder="至少 8 位，需同时包含字母和数字"
                    value={resetNewPassword}
                    onChange={(e) => setResetNewPassword(e.target.value)}
                    disabled={resetting}
                    autoComplete="new-password"
                    autoFocus
                    required
                  />
                </label>
                <label className="login-field">
                  <span className="login-label">确认新密码</span>
                  <input
                    type="password"
                    className="login-input"
                    placeholder="请再次输入新密码"
                    value={resetConfirmPassword}
                    onChange={(e) => setResetConfirmPassword(e.target.value)}
                    disabled={resetting}
                    autoComplete="new-password"
                    required
                  />
                </label>
                <div className="modal-footer">
                  <button
                    type="button"
                    className="btn btn-secondary"
                    onClick={() => setResetTarget(null)}
                    disabled={resetting}
                  >
                    取消
                  </button>
                  <button type="submit" className="btn btn-primary" disabled={resetting}>
                    {resetting ? '提交中...' : '确认重置密码'}
                  </button>
                </div>
              </form>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
