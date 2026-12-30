// 前端认证状态流转与登录/登出/401 失效处理工具函数

import {
  fetchCurrentUser,
  loginWithCredentials,
  logoutSession,
} from '../api/client.ts';
import type { AuthRole, AuthUser, LoginRequest } from '../types/api.ts';

export type AuthStatus = 'checking' | 'authenticated' | 'unauthenticated';

export interface AuthState {
  status: AuthStatus;
  user: AuthUser | null;
  notice: string | null;
}

// 创建初始认证状态（页面首次挂载时等待 GET /api/auth/me 检查会话）
export function createInitialAuthState(): AuthState {
  return {
    status: 'checking',
    user: null,
    notice: null,
  };
}

// 将角色枚举转换为中文展示标签
export function formatRoleLabel(role: AuthRole): string {
  return role === 'admin' ? '管理员' : '只读查看';
}

// 检查当前浏览器会话是否有效
export async function checkAuthSession(
  fetcher: typeof fetchCurrentUser = fetchCurrentUser,
  signal?: AbortSignal,
): Promise<AuthState> {
  try {
    const res = await fetcher(signal);
    return {
      status: 'authenticated',
      user: res.user,
      notice: null,
    };
  } catch {
    return {
      status: 'unauthenticated',
      user: null,
      notice: null,
    };
  }
}

// 执行登录并返回最新的认证状态或错误提示
export async function submitLogin(
  credentials: LoginRequest,
  loginFn: typeof loginWithCredentials = loginWithCredentials,
): Promise<{ ok: true; state: AuthState } | { ok: false; error: string }> {
  const username = credentials.username.trim();
  const password = credentials.password;
  if (!username || !password) {
    return { ok: false, error: '请输入用户名和密码' };
  }

  try {
    const res = await loginFn({ username, password });
    return {
      ok: true,
      state: {
        status: 'authenticated',
        user: res.user,
        notice: null,
      },
    };
  } catch (err: unknown) {
    const message = err instanceof Error ? err.message : '登录失败，请稍后重试';
    return { ok: false, error: message };
  }
}

// 执行退出登录，无论后端是否已过期均清理本地认证状态并返回登录页
export async function submitLogout(
  logoutFn: typeof logoutSession = logoutSession,
): Promise<AuthState> {
  try {
    await logoutFn();
  } catch {
    // 即使网络异常或会话已失效，前端也必须清空本地认证态
  }
  return {
    status: 'unauthenticated',
    user: null,
    notice: null,
  };
}

// 处理任意受保护接口返回的 401 响应：清空认证状态并提示重新登录
export function applyUnauthorizedReset(prev: AuthState): AuthState {
  if (prev.status === 'unauthenticated' && prev.user === null) {
    return prev;
  }
  return {
    status: 'unauthenticated',
    user: null,
    notice: prev.status === 'authenticated' ? '登录状态已失效，请重新登录' : null,
  };
}
