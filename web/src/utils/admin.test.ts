// 管理员用户管理、在线会话与修改密码前端单元测试

import { afterEach, describe, it } from 'node:test';
import assert from 'node:assert/strict';

import {
  ApiError,
  setUnauthorizedHandler,
} from '../api/client.ts';
import type { AdminSessionItem, AuthUser } from '../types/api.ts';
import {
  formatAdminTimestamp,
  kickAdminSession,
  loadAdminSessions,
  loadAdminUsers,
  submitChangeOwnPassword,
  submitCreateUser,
  submitResetUserPassword,
  summarizeUserAgent,
  toggleUserStatus,
  validateChangePasswordForm,
  validateCreateUserForm,
  validatePasswordStrengthInput,
  validateUsernameInput,
} from './admin.ts';

const originalFetch = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = originalFetch;
  setUnauthorizedHandler(null);
});

const demoAdmin: AuthUser = {
  id: 1,
  username: 'demo-admin',
  display_name: 'Demo Admin',
  role: 'admin',
  enabled: true,
  created_at: '2026-06-15T08:00:00Z',
  updated_at: '2026-06-15T08:00:00Z',
};

const demoViewer: AuthUser = {
  id: 2,
  username: 'demo-viewer',
  display_name: 'Demo Viewer',
  role: 'viewer',
  enabled: true,
  created_at: '2026-06-15T09:00:00Z',
  updated_at: '2026-06-15T09:00:00Z',
};

const demoSessions: AdminSessionItem[] = [
  {
    id: 10,
    session_prefix: 'sid-10-a1b2c3d4',
    user_id: 1,
    username: 'demo-admin',
    display_name: 'Demo Admin',
    role: 'admin',
    ip: '127.0.0.1',
    user_agent: 'Mozilla/5.0 DemoBrowser/1.0',
    created_at: '2026-06-15T10:00:00Z',
    expires_at: '2026-06-16T10:00:00Z',
    is_current: true,
  },
  {
    id: 11,
    session_prefix: 'sid-11-e5f60718',
    user_id: 2,
    username: 'demo-viewer',
    display_name: 'Demo Viewer',
    role: 'viewer',
    ip: '198.51.100.22',
    user_agent: 'Mozilla/5.0 ViewerClient/2.0',
    created_at: '2026-06-15T10:30:00Z',
    expires_at: '2026-06-16T10:30:00Z',
    is_current: false,
  },
];

describe('表单输入校验规则', () => {
  it('校验用户名与密码强度规则', () => {
    assert.equal(validateUsernameInput('ab') !== null, true);
    assert.equal(validateUsernameInput('bad user!') !== null, true);
    assert.equal(validateUsernameInput('ops_user-01.dev'), null);

    assert.equal(validatePasswordStrengthInput('short1') !== null, true);
    assert.equal(validatePasswordStrengthInput('12345678') !== null, true);
    assert.equal(validatePasswordStrengthInput('onlyletters') !== null, true);
    assert.equal(validatePasswordStrengthInput('StrongPass123!'), null);
  });

  it('校验创建用户与修改密码表单边界条件', () => {
    assert.equal(
      validateCreateUserForm({
        username: 'ops-viewer',
        password: 'StrongPass123!',
        role: 'viewer',
      }),
      null,
    );
    assert.equal(
      validateChangePasswordForm('OldPass123!', 'OldPass123!', 'OldPass123!') !== null,
      true,
    );
    assert.equal(
      validateChangePasswordForm('OldPass123!', 'NewPass456!', 'Mismatch456!') !== null,
      true,
    );
    assert.equal(
      validateChangePasswordForm('OldPass123!', 'NewPass456!', 'NewPass456!'),
      null,
    );
  });
});

describe('管理员用户管理 API 辅助流程', () => {
  it('拉取用户列表并正确处理 403 权限不足', async () => {
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ users: [demoAdmin, demoViewer] }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const okRes = await loadAdminUsers();
    assert.equal(okRes.ok, true);
    if (okRes.ok) {
      assert.equal(okRes.users.length, 2);
      assert.equal(okRes.users[1].username, 'demo-viewer');
    }

    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ code: 'forbidden', error: '当前角色无权执行此操作' }), {
        status: 403,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const forbiddenRes = await loadAdminUsers();
    assert.equal(forbiddenRes.ok, false);
    if (!forbiddenRes.ok) {
      assert.match(forbiddenRes.error, /无权执行该操作/);
    }
  });

  it('创建用户调用 POST /api/admin/users 并处理 409 用户名冲突', async () => {
    let capturedURL = '';
    let capturedMethod = '';
    globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      capturedURL = String(input);
      capturedMethod = init?.method || '';
      return new Response(JSON.stringify({ user: demoViewer }), {
        status: 201,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;

    const created = await submitCreateUser({
      username: 'demo-viewer',
      password: 'StrongPass123!',
      role: 'viewer',
    });
    assert.equal(capturedURL, '/api/admin/users');
    assert.equal(capturedMethod, 'POST');
    assert.equal(created.ok, true);

    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ code: 'username_exists', error: '用户名已存在' }), {
        status: 409,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const conflict = await submitCreateUser({
      username: 'demo-viewer',
      password: 'StrongPass123!',
      role: 'viewer',
    });
    assert.equal(conflict.ok, false);
    if (!conflict.ok) {
      assert.match(conflict.error, /用户名已存在/);
    }
  });

  it('禁用用户时拦截自我禁用并支持禁用其他用户', async () => {
    const selfRes = await toggleUserStatus(demoAdmin, demoAdmin.id, false);
    assert.equal(selfRes.ok, false);

    let capturedPath = '';
    let capturedMethod = '';
    globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      capturedPath = String(input);
      capturedMethod = init?.method || '';
      return new Response(
        JSON.stringify({ user: { ...demoViewer, enabled: false }, revoked_sessions: 2 }),
        {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        },
      );
    }) as typeof fetch;

    const disabled = await toggleUserStatus(demoViewer, demoAdmin.id, false);
    assert.equal(capturedPath, '/api/admin/users/2/status');
    assert.equal(capturedMethod, 'PATCH');
    assert.equal(disabled.ok, true);
    if (disabled.ok) {
      assert.equal(disabled.user.enabled, false);
      assert.equal(disabled.revokedSessions, 2);
    }
  });

  it('重置他人密码拦截自我重置并正确调用 POST /api/admin/users/{id}/reset-password', async () => {
    const selfReset = await submitResetUserPassword(
      demoAdmin.id,
      demoAdmin.id,
      'StrongPass999!',
      'StrongPass999!',
    );
    assert.equal(selfReset.ok, false);

    let capturedPath = '';
    globalThis.fetch = (async (input: string | URL | Request) => {
      capturedPath = String(input);
      return new Response(
        JSON.stringify({ status: 'ok', user: demoViewer, revoked_sessions: 1 }),
        {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        },
      );
    }) as typeof fetch;

    const res = await submitResetUserPassword(
      demoViewer.id,
      demoAdmin.id,
      'StrongReset999!',
      'StrongReset999!',
    );
    assert.equal(capturedPath, '/api/admin/users/2/reset-password');
    assert.equal(res.ok, true);
    if (res.ok) {
      assert.equal(res.revokedSessions, 1);
    }
  });
});

describe('在线会话与个人修改密码辅助流程', () => {
  it('拉取在线会话列表并执行强制下线，401 自动触发全局回调', async () => {
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ sessions: demoSessions }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const listed = await loadAdminSessions();
    assert.equal(listed.ok, true);
    if (listed.ok) {
      assert.equal(listed.sessions.length, 2);
      assert.equal(listed.sessions[0].is_current, true);
      assert.equal(listed.sessions[1].session_prefix, 'sid-11-e5f60718');
    }

    let deletePath = '';
    let deleteMethod = '';
    globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
      deletePath = String(input);
      deleteMethod = init?.method || '';
      return new Response(
        JSON.stringify({ status: 'ok', revoked_session_id: 11, revoked_current: false }),
        {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        },
      );
    }) as typeof fetch;

    const kicked = await kickAdminSession(11);
    assert.equal(deletePath, '/api/admin/sessions/11');
    assert.equal(deleteMethod, 'DELETE');
    assert.equal(kicked.ok, true);

    let unauthorizedCount = 0;
    setUnauthorizedHandler(() => {
      unauthorizedCount += 1;
    });
    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ code: 'unauthorized', error: '会话已失效' }), {
        status: 401,
        headers: { 'Content-Type': 'application/json' },
      })) as typeof fetch;

    const unauthRes = await loadAdminSessions();
    assert.equal(unauthRes.ok, false);
    assert.equal(unauthorizedCount, 1);
  });

  it('自助修改密码调用 POST /api/auth/change-password 并处理错误密码', async () => {
    let capturedPath = '';
    globalThis.fetch = (async (input: string | URL | Request) => {
      capturedPath = String(input);
      return new Response(JSON.stringify({ status: 'ok', revoked_other_sessions: 1 }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      });
    }) as typeof fetch;

    const okRes = await submitChangeOwnPassword('OldPass123!', 'NewPass456!', 'NewPass456!');
    assert.equal(capturedPath, '/api/auth/change-password');
    assert.equal(okRes.ok, true);
    if (okRes.ok) {
      assert.equal(okRes.revokedOtherSessions, 1);
    }

    const errRes = await submitChangeOwnPassword(
      'WrongPass123!',
      'NewPass456!',
      'NewPass456!',
      async () => {
        throw new ApiError(400, 'invalid_current_password', '当前密码不正确');
      },
    );
    assert.equal(errRes.ok, false);
    if (!errRes.ok) {
      assert.match(errRes.error, /当前密码不正确/);
    }
  });

  it('格式化时间戳与截断 User-Agent', () => {
    assert.equal(formatAdminTimestamp(undefined), '—');
    assert.match(formatAdminTimestamp('2026-06-15T10:30:00Z'), /^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/);
    assert.equal(summarizeUserAgent(''), '未知客户端');
    assert.equal(summarizeUserAgent('ShortAgent/1.0'), 'ShortAgent/1.0');
    assert.equal(summarizeUserAgent('A'.repeat(60)).endsWith('...'), true);
  });
});
