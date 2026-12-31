// 已保存查询右侧抽屉组件：展示当前认证用户自己的保存查询，支持一键应用、复制分享链接与删除

import { useEffect, useState } from 'react';
import type { SavedQueryItem } from '../types/api.ts';
import { formatAdminTimestamp } from '../utils/admin.ts';
import {
  buildShareableFilterURL,
  copyTextToClipboard,
  formatSavedQuerySummary,
  submitDeleteSavedQuery,
} from '../utils/savedQueries.ts';

interface SavedQueriesDrawerProps {
  open: boolean;
  items: SavedQueryItem[];
  loading: boolean;
  error: string | null;
  onClose: () => void;
  onRefresh: () => void;
  onOpenSaveModal: () => void;
  onApply: (item: SavedQueryItem) => void;
  onDeleted: (deletedId: number) => void;
}

export function SavedQueriesDrawer({
  open,
  items,
  loading,
  error,
  onClose,
  onRefresh,
  onOpenSaveModal,
  onApply,
  onDeleted,
}: SavedQueriesDrawerProps) {
  const [busyId, setBusyId] = useState<number | null>(null);
  const [copiedId, setCopiedId] = useState<number | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);

  // 打开抽屉时清理上次操作提示
  useEffect(() => {
    if (!open) {
      return;
    }
    setActionError(null);
    setActionNotice(null);
    setCopiedId(null);
  }, [open]);

  // 按 Escape 键关闭抽屉
  useEffect(() => {
    if (!open) {
      return;
    }
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        onClose();
      }
    };
    document.addEventListener('keydown', handleKeyDown);
    return () => document.removeEventListener('keydown', handleKeyDown);
  }, [open, onClose]);

  if (!open) {
    return null;
  }

  const handleCopyShareLink = async (item: SavedQueryItem) => {
    setActionError(null);
    const shareURL = buildShareableFilterURL(item.filters);
    const ok = await copyTextToClipboard(shareURL);
    if (ok) {
      setCopiedId(item.id);
      setActionNotice(`已复制「${item.name}」的分享链接`);
      window.setTimeout(() => {
        setCopiedId((current) => (current === item.id ? null : current));
      }, 2200);
    } else {
      setActionError('复制到剪贴板失败，请检查浏览器剪贴板权限');
    }
  };

  const handleDelete = async (item: SavedQueryItem) => {
    if (busyId !== null) {
      return;
    }
    setActionError(null);
    setActionNotice(null);
    setBusyId(item.id);

    const res = await submitDeleteSavedQuery(item.id);
    setBusyId(null);

    if (!res.ok) {
      setActionError(res.error);
      return;
    }
    onDeleted(res.deletedId);
    setActionNotice(`已删除保存查询「${item.name}」`);
  };

  return (
    <div
      className="drawer-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label="已保存查询列表"
      onClick={(event) => {
        if (event.target === event.currentTarget) {
          onClose();
        }
      }}
    >
      <aside className="detail-drawer saved-queries-drawer">
        <div className="drawer-header">
          <div className="drawer-title-row">
            <h2 className="drawer-title">已保存查询</h2>
            <span className="drawer-env-pill">{items.length} 条</span>
          </div>
          <div className="saved-drawer-header-actions">
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={onOpenSaveModal}
            >
              + 保存当前查询
            </button>
            <button
              type="button"
              className="btn btn-secondary btn-sm"
              onClick={onRefresh}
              disabled={loading}
            >
              {loading ? '刷新中...' : '刷新'}
            </button>
            <button
              type="button"
              className="drawer-close-btn"
              onClick={onClose}
              aria-label="关闭已保存查询抽屉"
            >
              ✕
            </button>
          </div>
        </div>

        <div className="saved-drawer-body">
          <div className="saved-drawer-tip">
            每个账号的已保存查询相互隔离；分享链接仅包含安全的筛选条件参数，不包含任何登录凭据。
          </div>

          {actionError && (
            <div className="login-alert" role="alert">
              {actionError}
            </div>
          )}
          {actionNotice && (
            <div className="modal-success" role="status">
              {actionNotice}
            </div>
          )}

          {loading && items.length === 0 ? (
            <div className="inline-state">正在加载已保存查询...</div>
          ) : error ? (
            <div className="admin-empty-box error">
              <span>{error}</span>
              <button type="button" className="btn btn-secondary btn-sm" onClick={onRefresh}>
                重试
              </button>
            </div>
          ) : items.length === 0 ? (
            <div className="saved-empty-state">
              <div className="saved-empty-title">暂无已保存查询</div>
              <div className="saved-empty-desc">
                先在筛选栏组合时间范围、服务、环境、级别或关键词，再点击「保存当前查询」快速沉淀常用排查视图。
              </div>
              <button type="button" className="btn btn-primary btn-sm" onClick={onOpenSaveModal}>
                保存当前查询
              </button>
            </div>
          ) : (
            <ul className="saved-query-list">
              {items.map((item) => {
                const chips = formatSavedQuerySummary(item.filters);
                const isDeleting = busyId === item.id;
                const isCopied = copiedId === item.id;

                return (
                  <li key={item.id} className="saved-query-card">
                    <div className="saved-query-card-top">
                      <div className="saved-query-card-meta">
                        <div className="saved-query-name">{item.name}</div>
                        {item.description && (
                          <div className="saved-query-desc">{item.description}</div>
                        )}
                      </div>
                      <span className="saved-query-time mono">
                        {formatAdminTimestamp(item.updated_at || item.created_at)}
                      </span>
                    </div>

                    <div className="saved-query-chips">
                      {chips.map((chip) => (
                        <span key={chip} className="saved-query-chip mono">
                          {chip}
                        </span>
                      ))}
                    </div>

                    <div className="saved-query-card-actions">
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        onClick={() => {
                          onApply(item);
                          onClose();
                        }}
                        disabled={isDeleting}
                      >
                        应用
                      </button>
                      <button
                        type="button"
                        className="btn btn-secondary btn-sm"
                        onClick={() => void handleCopyShareLink(item)}
                        disabled={isDeleting}
                      >
                        {isCopied ? '已复制链接' : '复制分享链接'}
                      </button>
                      <button
                        type="button"
                        className="btn btn-danger-outline btn-sm"
                        onClick={() => void handleDelete(item)}
                        disabled={isDeleting}
                      >
                        {isDeleting ? '删除中...' : '删除'}
                      </button>
                    </div>
                  </li>
                );
              })}
            </ul>
          )}
        </div>
      </aside>
    </div>
  );
}
