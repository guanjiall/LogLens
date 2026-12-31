// 管理员用户管理、在线会话控制与个人修改密码的前端校验与业务辅助函数

import {
  changeOwnPassword,
  createAdminUser,
  fetchAdminSessions,
  fetchAdminUsers,
  resetAdminUserPassword,
  revokeAdminSession,
  revokeAdminUserSessions,
  updateAdminUserStatus,
} from '../api/client.ts';
import type {
  AdminSessionItem,
  AuthRole,
  AuthUser,
  ChangePasswordRequest,
  CreateUserRequest,
} from '../types/api.ts';

const USERNAME_PATTERN = /^[a-zA-Z0-9._-]{3,64}$/;

// 校验用户名格式（与后端规则一致：3-64 位字母、数字及 . _ -）
export function validateUsernameInput(raw: string): string | null {
  const username = raw.trim();
  if (!username) {
    return '请输入用户名';
  }
  if (!USERNAME_PATTERN.test(username)) {
    return '用户名须为 3-64 位，仅支持字母、数字及 . _ -';
  }
  return null;
}

// 校验密码强度（与后端规则一致：8-72 字节，同时包含字母与数字）
export function validatePasswordStrengthInput(password: string): string | null {
  if (password.length < 8) {
    return '密码长度至少为 8 位，且需同时包含字母和数字';
  }
  const byteLength = new TextEncoder().encode(password).length;
  if (byteLength > 72) {
    return '密码长度不能超过 72 字节';
  }
  if (!/[a-zA-Z]/.test(password) || !/[0-9]/.test(password)) {
    return '密码强度不足：需同时包含字母和数字';
  }
  return null;
}

// 校验新建用户表单输入
export function validateCreateUserForm(input: {
  username: string;
  displayName?: string;
  password: string;
  role: AuthRole;
}): string | null {
  const userErr = validateUsernameInput(input.username);
  if (userErr) {
    return userErr;
  }
  if (input.displayName && input.displayName.trim().length > 64) {
    return '显示名称不能超过 64 个字符';
  }
  if (input.role !== 'admin' && input.role !== 'viewer') {
    return '请选择有效的用户角色';
  }
  return validatePasswordStrengthInput(input.password);
}

// 校验管理员重置密码表单输入
export function validateResetPasswordForm(newPassword: string, confirmPassword: string): string | null {
  const strengthErr = validatePasswordStrengthInput(newPassword);
  if (strengthErr) {
    return strengthErr;
  }
  if (newPassword !== confirmPassword) {
    return '两次输入的新密码不一致';
  }
  return null;
}

// 校验用户自助修改密码表单输入
export function validateChangePasswordForm(
  currentPassword: string,
  newPassword: string,
  confirmPassword: string,
): string | null {
  if (!currentPassword) {
    return '请输入当前密码';
  }
  const strengthErr = validatePasswordStrengthInput(newPassword);
  if (strengthErr) {
    return strengthErr;
  }
  if (currentPassword === newPassword) {
    return '新密码不能与当前密码相同';
  }
  if (newPassword !== confirmPassword) {
    return '两次输入的新密码不一致';
  }
  return null;
}

// 格式化后端 ISO 时间为本地可读时间字符串
export function formatAdminTimestamp(iso?: string): string {
  if (!iso) {
    return '—';
  }
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) {
    return iso;
  }
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`;
}

// 提炼简洁的客户端 User-Agent 展示文本
export function summarizeUserAgent(ua?: string): string {
  const trimmed = (ua || '').trim();
  if (!trimmed) {
    return '未知客户端';
  }
  if (trimmed.length <= 44) {
    return trimmed;
  }
  return `${trimmed.slice(0, 44)}...`;
}

// 拉取用户列表
export async function loadAdminUsers(
  fetcher: typeof fetchAdminUsers = fetchAdminUsers,
  signal?: AbortSignal,
): Promise<{ ok: true; users: AuthUser[] } | { ok: false; error: string }> {
  try {
    const res = await fetcher(signal);
    return { ok: true, users: res.users };
  } catch (err: unknown) {
    return { ok: false, error: err instanceof Error ? err.message : '加载用户列表失败' };
  }
}

// 提交创建新用户
export async function submitCreateUser(
  payload: CreateUserRequest,
  createFn: typeof createAdminUser = createAdminUser,
): Promise<{ ok: true; user: AuthUser } | { ok: false; error: string }> {
  const validationErr = validateCreateUserForm({
    username: payload.username,
    displayName: payload.display_name,
    password: payload.password,
    role: payload.role,
  });
  if (validationErr) {
    return { ok: false, error: validationErr };
  }

  try {
    const res = await createFn({
      username: payload.username.trim(),
      display_name: payload.display_name?.trim() || undefined,
      password: payload.password,
      role: payload.role,
      enabled: payload.enabled ?? true,
    });
    return { ok: true, user: res.user };
  } catch (err: unknown) {
    return { ok: false, error: err instanceof Error ? err.message : '创建用户失败' };
  }
}

// 切换用户启用/禁用状态（拦截禁用自身账号）
export async function toggleUserStatus(
  targetUser: AuthUser,
  currentUserId: number,
  nextEnabled: boolean,
  updateFn: typeof updateAdminUserStatus = updateAdminUserStatus,
): Promise<
  | { ok: true; user: AuthUser; revokedSessions: number }
  | { ok: false; error: string }
> {
  if (targetUser.id === currentUserId && !nextEnabled) {
    return { ok: false, error: '不能禁用当前登录的管理员账号' };
  }
  try {
    const res = await updateFn(targetUser.id, { enabled: nextEnabled });
    return { ok: true, user: res.user, revokedSessions: res.revoked_sessions };
  } catch (err: unknown) {
    return { ok: false, error: err instanceof Error ? err.message : '更新用户状态失败' };
  }
}

// 提交管理员重置他人密码
export async function submitResetUserPassword(
  targetUserId: number,
  currentUserId: number,
  newPassword: string,
  confirmPassword: string,
  resetFn: typeof resetAdminUserPassword = resetAdminUserPassword,
): Promise<
  | { ok: true; user: AuthUser; revokedSessions: number }
  | { ok: false; error: string }
> {
  if (targetUserId === currentUserId) {
    return { ok: false, error: '修改本人密码请使用个人修改密码功能' };
  }
  const validationErr = validateResetPasswordForm(newPassword, confirmPassword);
  if (validationErr) {
    return { ok: false, error: validationErr };
  }
  try {
    const res = await resetFn(targetUserId, { new_password: newPassword });
    return { ok: true, user: res.user, revokedSessions: res.revoked_sessions };
  } catch (err: unknown) {
    return { ok: false, error: err instanceof Error ? err.message : '重置密码失败' };
  }
}

// 拉取在线会话列表
export async function loadAdminSessions(
  fetcher: typeof fetchAdminSessions = fetchAdminSessions,
  signal?: AbortSignal,
): Promise<{ ok: true; sessions: AdminSessionItem[] } | { ok: false; error: string }> {
  try {
    const res = await fetcher(signal);
    return { ok: true, sessions: res.sessions };
  } catch (err: unknown) {
    return { ok: false, error: err instanceof Error ? err.message : '加载在线会话失败' };
  }
}

// 强制踢下线单个会话
export async function kickAdminSession(
  sessionId: number,
  revokeFn: typeof revokeAdminSession = revokeAdminSession,
): Promise<{ ok: true; revokedCurrent: boolean } | { ok: false; error: string }> {
  try {
    const res = await revokeFn(sessionId);
    return { ok: true, revokedCurrent: Boolean(res.revoked_current) };
  } catch (err: unknown) {
    return { ok: false, error: err instanceof Error ? err.message : '强制下线失败' };
  }
}

// 强制踢下线某用户的全部会话
export async function kickAllUserSessions(
  userId: number,
  revokeFn: typeof revokeAdminUserSessions = revokeAdminUserSessions,
): Promise<
  | { ok: true; revokedSessions: number; revokedCurrent: boolean }
  | { ok: false; error: string }
> {
  try {
    const res = await revokeFn(userId);
    return {
      ok: true,
      revokedSessions: res.revoked_sessions,
      revokedCurrent: Boolean(res.revoked_current),
    };
  } catch (err: unknown) {
    return { ok: false, error: err instanceof Error ? err.message : '清理用户会话失败' };
  }
}

// 提交当前登录用户的自助修改密码
export async function submitChangeOwnPassword(
  currentPassword: string,
  newPassword: string,
  confirmPassword: string,
  changeFn: typeof changeOwnPassword = changeOwnPassword,
): Promise<{ ok: true; revokedOtherSessions: number } | { ok: false; error: string }> {
  const validationErr = validateChangePasswordForm(currentPassword, newPassword, confirmPassword);
  if (validationErr) {
    return { ok: false, error: validationErr };
  }
  const payload: ChangePasswordRequest = {
    current_password: currentPassword,
    new_password: newPassword,
  };
  try {
    const res = await changeFn(payload);
    return { ok: true, revokedOtherSessions: res.revoked_other_sessions ?? 0 };
  } catch (err: unknown) {
    return { ok: false, error: err instanceof Error ? err.message : '修改密码失败' };
  }
}
