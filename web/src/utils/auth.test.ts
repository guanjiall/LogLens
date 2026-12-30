// 前端认证流程单元测试：覆盖登录、登出、CSRF Cookie 读取与 401 自动回跳登录页

import { afterEach, describe, it } from 'node:test';
import assert from 'node:assert/strict';

import {
  ApiError,
  fetchFacets,
  fetchHistogram,
  fetchLogs,
  fetchMethodRanking,
  loginWithCredentials,
  logoutSession,
  readCookieValue,
  setUnauthorizedHandler,
} from '../api/client.ts';
import type { AuthUser } from '../types/api.ts';
import {
  applyUnauthorizedReset,
  checkAuthSession,
  createInitialAuthState,
  formatRoleLabel,
  submitLogin,
  submitLogout,
} from './auth.ts';

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
  setUnauthorizedHandler(null);
});

const sampleAdmin: AuthUser = {
  id: 1,
  username: 'demo-admin',
  display_name: 'demo-admin',
  role: 'admin',
  enabled: true,
  last_login_at: '2026-06-15T12:00:00Z',
};

describe('前端登录与登出流程', () => {
  it('登录成功返回 authenticated 状态并保留用户信息', async () => {
    let capturedURL = '';
    let capturedMethod = '';
    globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      capturedURL = String(input);
      capturedMethod = init?.method || '';
      return new Response(JSON.stringify({ user: sampleAdmin }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;

    const result = await submitLogin(
      { username: '  demo-admin  ', password: 'Synthetic-Pass-1!' },
      loginWithCredentials,
    );

    assert.equal(capturedURL, '/api/auth/login');
    assert.equal(capturedMethod, 'POST');
    assert.equal(result.ok, true);
    if (result.ok) {
      assert.equal(result.state.status, 'authenticated');
      assert.equal(result.state.user?.username, 'demo-admin');
      assert.equal(result.state.user?.role, 'admin');
    }
  });

  it('登录失败返回统一错误提示且不触发全局 401 跳转回调', async () => {
    let unauthorizedTriggered = 0;
    setUnauthorizedHandler(() => {
      unauthorizedTriggered += 1;
    });

    globalThis.fetch = (async () => {
      return new Response(
        JSON.stringify({ code: 'invalid_credentials', error: '用户名或密码错误' }),
        {
          status: 401,
          headers: { 'Content-Type': 'application/json' },
        },
      );
    }) as typeof fetch;

    const result = await submitLogin(
      { username: 'demo-admin', password: 'wrong-password' },
      loginWithCredentials,
    );

    assert.equal(result.ok, false);
    if (!result.ok) {
      assert.equal(result.error, '用户名或密码错误');
    }
    assert.equal(unauthorizedTriggered, 0);
  });

  it('空用户名或空密码在发送请求前被拦截', async () => {
    let fetchCalled = false;
    globalThis.fetch = (async () => {
      fetchCalled = true;
      return new Response('{}', { status: 200 });
    }) as typeof fetch;

    const res = await submitLogin({ username: '   ', password: '' }, loginWithCredentials);
    assert.equal(res.ok, false);
    assert.equal(fetchCalled, false);
  });

  it('登出流程调用 POST /api/auth/logout 并清空认证状态', async () => {
    let calledLogout = false;
    globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      if (String(input) === '/api/auth/logout' && init?.method === 'POST') {
        calledLogout = true;
      }
      return new Response(JSON.stringify({ status: 'ok' }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;

    const nextState = await submitLogout(logoutSession);
    assert.equal(calledLogout, true);
    assert.equal(nextState.status, 'unauthenticated');
    assert.equal(nextState.user, null);
  });
});

describe('401 自动清理认证状态并回跳登录页', () => {
  it('任意受保护查询接口返回 401 均自动触发全局未认证回调并重置认证态', async () => {
    let authState = {
      status: 'authenticated' as const,
      user: sampleAdmin,
      notice: null as string | null,
    };

    let triggerCount = 0;
    setUnauthorizedHandler(() => {
      triggerCount += 1;
      authState = applyUnauthorizedReset(authState) as typeof authState;
    });

    globalThis.fetch = (async () => {
      return new Response(
        JSON.stringify({ code: 'unauthorized', error: '未登录或登录状态已失效' }),
        {
          status: 401,
          headers: { 'Content-Type': 'application/json' },
        },
      );
    }) as typeof fetch;

    await assert.rejects(() => fetchLogs({}), (err: unknown) => err instanceof ApiError && err.status === 401);
    assert.equal(triggerCount, 1);
    assert.equal(authState.status, 'unauthenticated');
    assert.equal(authState.user, null);
    assert.equal(authState.notice, '登录状态已失效，请重新登录');

    await assert.rejects(() => fetchFacets({}), (err: unknown) => err instanceof ApiError && err.status === 401);
    await assert.rejects(() => fetchHistogram({}), (err: unknown) => err instanceof ApiError && err.status === 401);
    await assert.rejects(() => fetchMethodRanking({}), (err: unknown) => err instanceof ApiError && err.status === 401);
    assert.equal(triggerCount, 4);
  });

  it('首次加载检查会话时 401 返回 unauthenticated 状态', async () => {
    const initial = createInitialAuthState();
    assert.equal(initial.status, 'checking');

    globalThis.fetch = (async () => {
      return new Response(JSON.stringify({ code: 'unauthorized', error: '未登录' }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;

    const checked = await checkAuthSession();
    assert.equal(checked.status, 'unauthenticated');
    assert.equal(checked.user, null);
  });
});

describe('CSRF Cookie 读取与角色标签格式化', () => {
  it('正确解析 Cookie 中的 loglens_csrf 值', () => {
    assert.equal(readCookieValue('loglens_csrf', 'a=1; loglens_csrf=demo-token-123; b=2'), 'demo-token-123');
    assert.equal(readCookieValue('loglens_csrf', 'other=val'), '');
  });

  it('正确格式化角色中文展示标签', () => {
    assert.equal(formatRoleLabel('admin'), '管理员');
    assert.equal(formatRoleLabel('viewer'), '只读查看');
  });
});
