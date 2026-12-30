package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenMigrateAndIdempotency(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "nested", "loglens.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open() unexpected error: %v", err)
	}

	// 验证默认本地用户已初始化且不包含硬编码密钥
	viewer, err := st.GetUserByUsername(context.Background(), DefaultLocalViewer)
	if err != nil {
		t.Fatalf("GetUserByUsername(viewer): %v", err)
	}
	if viewer == nil || viewer.Role != RoleViewer || !viewer.IsActive {
		t.Fatalf("unexpected default viewer: %+v", viewer)
	}

	admin, err := st.GetUserByUsername(context.Background(), DefaultLocalAdmin)
	if err != nil {
		t.Fatalf("GetUserByUsername(admin): %v", err)
	}
	if admin == nil || admin.Role != RoleAdmin || !admin.IsActive {
		t.Fatalf("unexpected default admin: %+v", admin)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close() unexpected error: %v", err)
	}

	// 重新打开同一数据库文件以验证迁移具备幂等性
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("re-Open() unexpected error: %v", err)
	}
	defer st2.Close()

	// 验证重新打开后的数据库可正常读写系统配置
	if err := st2.SetSetting(context.Background(), "default_time_range", "24h"); err != nil {
		t.Fatalf("SetSetting(): %v", err)
	}
	val, ok, err := st2.GetSetting(context.Background(), "default_time_range")
	if err != nil || !ok || val != "24h" {
		t.Fatalf("GetSetting() = (%q, %v, %v), want (24h, true, nil)", val, ok, err)
	}
}

func TestRecordAndListAuditLogs(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) error: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	if err := st.RecordAuditLog(ctx, AuditLogEntry{
		Actor:         "local-viewer",
		ActorRole:     RoleViewer,
		Action:        "logs.search",
		Resource:      "/api/search",
		FilterSummary: `service=order-service controller=OrderController keyword="订单创建失败"`,
		StatusCode:    200,
		ResultCount:   12,
		DurationMS:    37,
	}); err != nil {
		t.Fatalf("RecordAuditLog(): %v", err)
	}

	entries, err := st.ListAuditLogs(ctx, 10)
	if err != nil {
		t.Fatalf("ListAuditLogs(): %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("len(entries) = %d, want 1", len(entries))
	}
	got := entries[0]
	if got.Actor != "local-viewer" || got.Action != "logs.search" || got.StatusCode != 200 || got.ResultCount != 12 {
		t.Errorf("unexpected audit entry: %+v", got)
	}
	if got.CreatedAt.IsZero() {
		t.Errorf("expected non-zero CreatedAt timestamp")
	}
}

func TestBootstrapAdminAndSessions(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) error: %v", err)
	}
	defer st.Close()

	ctx := context.Background()

	// 首次引导创建初始管理员账号
	created, err := st.BootstrapAdmin(ctx, "admin", "$2a$10$syntheticHashOne")
	if err != nil {
		t.Fatalf("BootstrapAdmin(1): %v", err)
	}
	if !created {
		t.Fatalf("expected first BootstrapAdmin to create user")
	}

	// 再次引导同一用户名绝不能覆盖原有密码哈希
	createdAgain, err := st.BootstrapAdmin(ctx, "admin", "$2a$10$syntheticHashTwo")
	if err != nil {
		t.Fatalf("BootstrapAdmin(2): %v", err)
	}
	if createdAgain {
		t.Fatalf("expected second BootstrapAdmin not to overwrite existing user")
	}

	u, err := st.GetUserByUsername(ctx, "admin")
	if err != nil || u == nil {
		t.Fatalf("GetUserByUsername(admin): user=%+v err=%v", u, err)
	}
	if u.PasswordHash != "$2a$10$syntheticHashOne" || u.Role != RoleAdmin || !u.Enabled {
		t.Fatalf("unexpected bootstrapped admin: %+v", u)
	}

	// 创建并查询会话（仅存哈希）
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	expiresAt := now.Add(24 * time.Hour)
	if err := st.CreateSession(ctx, u.ID, "sha256-demo-hash", now, expiresAt); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if err := st.UpdateUserLastLogin(ctx, u.ID, now); err != nil {
		t.Fatalf("UpdateUserLastLogin: %v", err)
	}

	sess, sessUser, err := st.GetSessionWithUser(ctx, "sha256-demo-hash")
	if err != nil || sess == nil || sessUser == nil {
		t.Fatalf("GetSessionWithUser: sess=%+v user=%+v err=%v", sess, sessUser, err)
	}
	if sessUser.Username != "admin" || sessUser.LastLoginAt == nil {
		t.Errorf("unexpected session user: %+v", sessUser)
	}

	// 禁用用户同步更新 enabled 与 is_active
	if err := st.SetUserEnabled(ctx, "admin", false); err != nil {
		t.Fatalf("SetUserEnabled(false): %v", err)
	}
	disabledUser, err := st.GetUserByUsername(ctx, "admin")
	if err != nil || disabledUser == nil || disabledUser.Enabled || disabledUser.IsActive {
		t.Fatalf("expected disabled user, got %+v (err=%v)", disabledUser, err)
	}

	// 删除会话后查询不到
	if err := st.DeleteSessionByTokenHash(ctx, "sha256-demo-hash"); err != nil {
		t.Fatalf("DeleteSessionByTokenHash: %v", err)
	}
	sessAfter, _, err := st.GetSessionWithUser(ctx, "sha256-demo-hash")
	if err != nil || sessAfter != nil {
		t.Fatalf("expected nil session after delete, got sess=%+v err=%v", sessAfter, err)
	}
}
