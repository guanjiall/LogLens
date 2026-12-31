// 保存当前筛选条件弹窗组件（允许输入查询名称与可选描述，并预览将保存的白名单筛选条件）

import { useEffect, useState, type FormEvent } from 'react';
import type { SavedQueryFilters, SavedQueryItem } from '../types/api.ts';
import {
  formatSavedQuerySummary,
  submitCreateSavedQuery,
} from '../utils/savedQueries.ts';

interface SaveQueryModalProps {
  open: boolean;
  filters: SavedQueryFilters;
  onClose: () => void;
  onSaved: (item: SavedQueryItem) => void;
}

export function SaveQueryModal({ open, filters, onClose, onSaved }: SaveQueryModalProps) {
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  // 每次打开弹窗时重置表单输入与错误提示
  useEffect(() => {
    if (!open) {
      return;
    }
    setName('');
    setDescription('');
    setError(null);
  }, [open]);

  // 按 Escape 键关闭弹窗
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

  const summaryChips = formatSavedQuerySummary(filters);

  const handleSubmit = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (submitting) {
      return;
    }
    setError(null);
    setSubmitting(true);

    const result = await submitCreateSavedQuery(name, description, filters);
    setSubmitting(false);

    if (!result.ok) {
      setError(result.error);
      return;
    }

    onSaved(result.item);
    onClose();
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="保存当前查询"
      onClick={(event) => {
        if (event.target === event.currentTarget && !submitting) {
          onClose();
        }
      }}
    >
      <div className="modal-card">
        <div className="modal-header">
          <div>
            <h3 className="modal-title">保存当前查询</h3>
            <div className="modal-subtitle">仅当前登录账号可见，可随时一键应用或复制分享链接</div>
          </div>
          <button
            type="button"
            className="drawer-close-btn"
            onClick={onClose}
            disabled={submitting}
            aria-label="关闭保存查询弹窗"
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

          <div className="saved-query-preview-box">
            <div className="saved-query-preview-label">将保存的筛选条件</div>
            <div className="saved-query-chips">
              {summaryChips.map((chip) => (
                <span key={chip} className="saved-query-chip mono">
                  {chip}
                </span>
              ))}
            </div>
          </div>

          <label className="login-field">
            <span className="login-label">查询名称</span>
            <input
              type="text"
              className="login-input"
              placeholder="例如：生产环境订单异常排查"
              value={name}
              maxLength={80}
              onChange={(e) => setName(e.target.value)}
              disabled={submitting}
              autoFocus
              required
            />
          </label>

          <label className="login-field">
            <span className="login-label">备注描述（可选）</span>
            <textarea
              className="saved-query-textarea"
              placeholder="补充用途说明，便于后续快速定位（最多 240 字）"
              value={description}
              maxLength={240}
              rows={2}
              onChange={(e) => setDescription(e.target.value)}
              disabled={submitting}
            />
          </label>

          <div className="modal-footer">
            <button
              type="button"
              className="btn btn-secondary"
              onClick={onClose}
              disabled={submitting}
            >
              取消
            </button>
            <button type="submit" className="btn btn-primary" disabled={submitting}>
              {submitting ? '保存中...' : '确认保存'}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
