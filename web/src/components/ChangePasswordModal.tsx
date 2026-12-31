// 当前登录用户自助修改密码弹窗（viewer 与 admin 均可从顶部用户菜单进入）

import { useEffect, useState, type FormEvent } from 'react';
import type { AuthUser } from '../types/api.ts';
import { submitChangeOwnPassword } from '../utils/admin.ts';

interface ChangePasswordModalProps {
  open: boolean;
  user: AuthUser;
  onClose: () => void;
}

export function ChangePasswordModal({ open, user, onClose }: ChangePasswordModalProps) {
  const [currentPassword, setCurrentPassword] = useState('');
  const [newPassword, setNewPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [success, setSuccess] = useState<string | null>(null);

  // 每次打开弹窗时重置输入与提示状态
  useEffect(() => {
    if (!open) {
      return;
    }
    setCurrentPassword('');
    setNewPassword('');
    setConfirmPassword('');
    setError(null);
    setSuccess(null);
  }, [open]);

  // 按 Escape 关闭弹窗
  useEffect(() => {
    if (!open) {
      return;
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !submitting) {
        onClose();
      }
    };
    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [open, submitting, onClose]);

  if (!open) {
    return null;
  }

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) {
      return;
    }
    setError(null);
    setSuccess(null);
    setSubmitting(true);

    const result = await submitChangeOwnPassword(currentPassword, newPassword, confirmPassword);
    setSubmitting(false);

    if (!result.ok) {
      setError(result.error);
      return;
    }

    setCurrentPassword('');
    setNewPassword('');
    setConfirmPassword('');
    setSuccess(
      result.revokedOtherSessions > 0
        ? `密码修改成功，已使其他 ${result.revokedOtherSessions} 个历史会话失效`
        : '密码修改成功，下次登录请使用新密码',
    );
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="修改当前账号密码"
      onClick={(event) => {
        if (event.target === event.currentTarget && !submitting) {
          onClose();
        }
      }}
    >
      <div className="modal-card">
        <div className="modal-header">
          <div>
            <h3 className="modal-title">修改密码</h3>
            <div className="modal-subtitle">
              当前账号：<span className="mono">{user.username}</span>
            </div>
          </div>
          <button
            type="button"
            className="drawer-close-btn"
            onClick={onClose}
            disabled={submitting}
            aria-label="关闭修改密码弹窗"
          >
            ✕
          </button>
        </div>

        <form className="modal-form" onSubmit={handleSubmit} noValidate>
          {error && (
            <div className="login-alert" role="alert">
              {error}
            </div>
          )}
          {success && (
            <div className="modal-success" role="status">
              {success}
            </div>
          )}

          <label className="login-field">
            <span className="login-label">当前密码</span>
            <input
              type="password"
              className="login-input"
              placeholder="请输入当前登录密码"
              value={currentPassword}
              onChange={(e) => setCurrentPassword(e.target.value)}
              disabled={submitting}
              autoComplete="current-password"
              autoFocus
              required
            />
          </label>

          <label className="login-field">
            <span className="login-label">新密码</span>
            <input
              type="password"
              className="login-input"
              placeholder="至少 8 位，需同时包含字母和数字"
              value={newPassword}
              onChange={(e) => setNewPassword(e.target.value)}
              disabled={submitting}
              autoComplete="new-password"
              required
            />
          </label>

          <label className="login-field">
            <span className="login-label">确认新密码</span>
            <input
              type="password"
              className="login-input"
              placeholder="请再次输入新密码"
              value={confirmPassword}
              onChange={(e) => setConfirmPassword(e.target.value)}
              disabled={submitting}
              autoComplete="new-password"
              required
            />
          </label>

          <div className="modal-hint">
            密码策略：长度 8-72 位，必须同时包含字母和数字；修改成功后其他终端的历史会话将自动失效。
          </div>

          <div className="modal-footer">
            <button
              type="button"
              className="btn btn-secondary"
              onClick={onClose}
              disabled={submitting}
            >
              关闭
            </button>
            <button type="submit" className="btn btn-primary" disabled={submitting}>
              {submitting ? '保存中...' : '保存新密码'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
