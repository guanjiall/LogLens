// LogLens 标准 Web 登录页面组件：提供用户名与密码输入、错误提示展示与登录提交加载态

import { type FormEvent, useState } from 'react';
import type { AuthUser, HealthResponse } from '../types/api.ts';
import { submitLogin } from '../utils/auth.ts';

interface LoginPageProps {
  health: HealthResponse | null;
  notice: string | null;
  onLoginSuccess: (user: AuthUser) => void;
}

export function LoginPage({ health, notice, onLoginSuccess }: LoginPageProps) {
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) {
      return;
    }

    setSubmitting(true);
    setError(null);

    const result = await submitLogin({ username, password });
    setSubmitting(false);

    if (!result.ok) {
      setError(result.error);
      return;
    }
    if (result.state.user) {
      onLoginSuccess(result.state.user);
    }
  };

  const activeMessage = error || notice;

  return (
    <div className="login-page">
      <div className="login-card" role="main">
        <div className="login-brand">
          <div className="brand-mark login-brand-mark" aria-hidden="true">
            <svg width="22" height="22" viewBox="0 0 24 24" fill="none">
              <circle cx="10.5" cy="10.5" r="6.5" stroke="currentColor" strokeWidth="2.2" />
              <path d="M15.5 15.5L20.5 20.5" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" />
              <path d="M8 10.5H13" stroke="#38bdf8" strokeWidth="2" strokeLinecap="round" />
            </svg>
          </div>
          <div>
            <h1 className="login-title">LogLens</h1>
            <p className="login-subtitle">日志检索控制台 · 身份认证</p>
          </div>
        </div>

        {activeMessage && (
          <div className="login-alert" role="alert">
            {activeMessage}
          </div>
        )}

        <form className="login-form" onSubmit={handleSubmit} noValidate>
          <div className="login-field">
            <label htmlFor="loglens-username" className="login-label">
              用户名
            </label>
            <input
              id="loglens-username"
              name="username"
              type="text"
              className="login-input"
              placeholder="请输入用户名"
              autoComplete="username"
              autoFocus
              disabled={submitting}
              value={username}
              onChange={(e) => setUsername(e.target.value)}
            />
          </div>

          <div className="login-field">
            <label htmlFor="loglens-password" className="login-label">
              密码
            </label>
            <input
              id="loglens-password"
              name="password"
              type="password"
              className="login-input"
              placeholder="请输入密码"
              autoComplete="current-password"
              disabled={submitting}
              value={password}
              onChange={(e) => setPassword(e.target.value)}
            />
          </div>

          <button
            type="submit"
            className="btn btn-primary login-submit-btn"
            disabled={submitting}
          >
            {submitting ? '正在登录...' : '登录'}
          </button>
        </form>

        <div className="login-footer">
          <span className="login-footer-env">
            环境：{health?.env || 'development'}
          </span>
          {health?.version && (
            <span className="login-footer-version mono">{health.version}</span>
          )}
        </div>
      </div>
    </div>
  );
}
