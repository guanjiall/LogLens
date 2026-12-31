package store

import (
	"context"
	"errors"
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

func TestUserManagementAndSessionStoreOperations(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) error: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	u, err := st.CreateUser(ctx, "alice", "Alice", "$2a$10$syntheticHashOne", RoleViewer, true)
	if err != nil {
		t.Fatalf("CreateUser(alice): %v", err)
	}

	// 重复用户名应返回 ErrDuplicateUsername
	if _, err := st.CreateUser(ctx, "alice", "Alice2", "$2a$10$syntheticHashTwo", RoleViewer, true); err == nil {
		t.Fatalf("expected duplicate username error")
	} else if !errors.Is(err, ErrDuplicateUsername) {
		t.Fatalf("expected ErrDuplicateUsername, got %v", err)
	}

	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	if err := st.CreateSessionWithMeta(ctx, u.ID, "hash-active-1", "198.51.100.10", "DemoBrowser/1.0", now, now.Add(2*time.Hour)); err != nil {
		t.Fatalf("CreateSessionWithMeta(1): %v", err)
	}
	if err := st.CreateSessionWithMeta(ctx, u.ID, "hash-active-2", "198.51.100.11", "DemoBrowser/2.0", now.Add(time.Minute), now.Add(2*time.Hour)); err != nil {
		t.Fatalf("CreateSessionWithMeta(2): %v", err)
	}
	// 已过期会话不应出现在活跃列表中
	if err := st.CreateSessionWithMeta(ctx, u.ID, "hash-expired", "198.51.100.12", "OldBrowser/1.0", now.Add(-3*time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatalf("CreateSessionWithMeta(expired): %v", err)
	}

	active, err := st.ListActiveSessions(ctx, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("ListActiveSessions: %v", err)
	}
	if len(active) != 2 {
		t.Fatalf("len(active) = %d, want 2", len(active))
	}
	if active[0].IP != "198.51.100.11" || active[0].UserAgent != "DemoBrowser/2.0" {
		t.Errorf("unexpected session metadata: %+v", active[0])
	}

	// 修改密码并保留当前会话（仅清理其他会话）
	revokedOthers, err := st.UpdateUserPasswordByID(ctx, u.ID, "$2a$10$syntheticHashNew", false, "hash-active-2")
	if err != nil {
		t.Fatalf("UpdateUserPasswordByID(keep current): %v", err)
	}
	if revokedOthers != 2 { // hash-active-1 + hash-expired
		t.Errorf("revokedOthers = %d, want 2", revokedOthers)
	}
	if sess, _, _ := st.GetSessionWithUser(ctx, "hash-active-2"); sess == nil {
		t.Fatalf("expected kept session hash-active-2 to remain valid")
	}

	// 禁用用户应在同一事务内立即清理其全部会话
	disabled, revokedOnDisable, err := st.SetUserEnabledByID(ctx, u.ID, false)
	if err != nil {
		t.Fatalf("SetUserEnabledByID(false): %v", err)
	}
	if disabled.Enabled || disabled.IsActive || revokedOnDisable != 1 {
		t.Fatalf("unexpected disable result: user=%+v revoked=%d", disabled, revokedOnDisable)
	}
	if sess, _, _ := st.GetSessionWithUser(ctx, "hash-active-2"); sess != nil {
		t.Fatalf("expected session to be revoked when user is disabled")
	}
}

func TestSavedQueriesCRUDAndUserIsolation(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) error: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	userA, err := st.CreateUser(ctx, "viewer-a", "Viewer A", "$2a$10$syntheticHashA", RoleViewer, true)
	if err != nil {
		t.Fatalf("CreateUser(viewer-a): %v", err)
	}
	userB, err := st.CreateUser(ctx, "viewer-b", "Viewer B", "$2a$10$syntheticHashB", RoleViewer, true)
	if err != nil {
		t.Fatalf("CreateUser(viewer-b): %v", err)
	}

	// 用户 A 创建两条已保存查询
	q1, err := st.CreateSavedQuery(ctx, userA.ID, "生产订单错误", "排查订单服务 ERROR", `{"preset":"24h","service":"order-service","level":"ERROR"}`)
	if err != nil {
		t.Fatalf("CreateSavedQuery(q1): %v", err)
	}
	q2, err := st.CreateSavedQuery(ctx, userA.ID, "支付超时告警", "", `{"preset":"1h","service":"payment-service","keyword":"timeout"}`)
	if err != nil {
		t.Fatalf("CreateSavedQuery(q2): %v", err)
	}

	// 同一用户下重名必须返回 ErrDuplicateSavedQueryName
	if _, err := st.CreateSavedQuery(ctx, userA.ID, "生产订单错误", "重复名称", `{"preset":"24h"}`); !errors.Is(err, ErrDuplicateSavedQueryName) {
		t.Fatalf("expected ErrDuplicateSavedQueryName for same user, got %v", err)
	}

	// 不同用户可以使用相同的查询名称
	qB, err := st.CreateSavedQuery(ctx, userB.ID, "生产订单错误", "用户 B 的同名查询", `{"preset":"6h","env":"staging"}`)
	if err != nil {
		t.Fatalf("CreateSavedQuery(userB same name): %v", err)
	}

	// 用户 A 仅能看到自己的两条记录，且按更新时间/创建时间倒序返回
	listA, err := st.ListSavedQueriesByUser(ctx, userA.ID)
	if err != nil {
		t.Fatalf("ListSavedQueriesByUser(A): %v", err)
	}
	if len(listA) != 2 || listA[0].ID != q2.ID || listA[1].ID != q1.ID {
		t.Fatalf("unexpected listA = %+v", listA)
	}

	// 用户 B 仅能看到自己的 1 条记录，无法读取或删除用户 A 的记录
	listB, err := st.ListSavedQueriesByUser(ctx, userB.ID)
	if err != nil {
		t.Fatalf("ListSavedQueriesByUser(B): %v", err)
	}
	if len(listB) != 1 || listB[0].ID != qB.ID {
		t.Fatalf("unexpected listB = %+v", listB)
	}
	if got, err := st.GetSavedQueryByIDForUser(ctx, q1.ID, userB.ID); err != nil || got != nil {
		t.Fatalf("user B should not see user A query: got=%+v err=%v", got, err)
	}
	if _, err := st.DeleteSavedQueryForUser(ctx, q1.ID, userB.ID); err == nil {
		t.Fatalf("user B should not delete user A query")
	}

	// 用户 A 可以正常删除自己的记录
	deleted, err := st.DeleteSavedQueryForUser(ctx, q1.ID, userA.ID)
	if err != nil || deleted == nil || deleted.ID != q1.ID {
		t.Fatalf("DeleteSavedQueryForUser(q1, A) = (%+v, %v), want deleted q1", deleted, err)
	}
	listAAfter, err := st.ListSavedQueriesByUser(ctx, userA.ID)
	if err != nil {
		t.Fatalf("ListSavedQueriesByUser(A after delete): %v", err)
	}
	if len(listAAfter) != 1 || listAAfter[0].ID != q2.ID {
		t.Fatalf("unexpected listAAfter = %+v", listAAfter)
	}
}

func TestQueryAuditLogsFilteringPaginationAndOrder(t *testing.T) {
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) error: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	base := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)

	// 写入跨时间点与相同时间点的审计记录，验证时间筛选、分页和倒序
	records := []AuditLogEntry{
		{Actor: "alice", ActorRole: RoleViewer, Action: "logs.search", Resource: "/api/search", FilterSummary: "first", StatusCode: 200, CreatedAt: base},
		{Actor: "alice", ActorRole: RoleViewer, Action: "logs.export", Resource: "/api/search/export", FilterSummary: "second-half-sec", StatusCode: 200, CreatedAt: base.Add(500 * time.Millisecond)},
		{Actor: "bob", ActorRole: RoleAdmin, Action: "admin.user.create", Resource: "/api/admin/users", FilterSummary: "third-tie-a", StatusCode: 201, CreatedAt: base.Add(2 * time.Second)},
		{Actor: "alice", ActorRole: RoleViewer, Action: "logs.search", Resource: "/api/search", FilterSummary: "fourth-tie-b", StatusCode: 200, CreatedAt: base.Add(2 * time.Second)},
	}
	for _, r := range records {
		if err := st.RecordAuditLog(ctx, r); err != nil {
			t.Fatalf("RecordAuditLog(%s): %v", r.FilterSummary, err)
		}
	}

	// 验证全量倒序（created_at DESC, id DESC）与分面列表
	allRes, err := st.QueryAuditLogs(ctx, AuditLogQuery{Limit: 10, Offset: 0})
	if err != nil {
		t.Fatalf("QueryAuditLogs(all): %v", err)
	}
	if allRes.Total != 4 || len(allRes.Items) != 4 {
		t.Fatalf("got total=%d len=%d, want 4", allRes.Total, len(allRes.Items))
	}
	wantSummaries := []string{"fourth-tie-b", "third-tie-a", "second-half-sec", "first"}
	for i, want := range wantSummaries {
		if allRes.Items[i].FilterSummary != want {
			t.Errorf("items[%d].FilterSummary = %q, want %q", i, allRes.Items[i].FilterSummary, want)
		}
	}
	if len(allRes.Actors) != 2 || len(allRes.Actions) != 3 {
		t.Errorf("unexpected facets actors=%v actions=%v", allRes.Actors, allRes.Actions)
	}

	// 验证时间范围 + actor 组合筛选与分页
	start := base.Add(200 * time.Millisecond)
	end := base.Add(2 * time.Second)
	filtered, err := st.QueryAuditLogs(ctx, AuditLogQuery{
		Actor:  "alice",
		Start:  &start,
		End:    &end,
		Limit:  1,
		Offset: 1,
	})
	if err != nil {
		t.Fatalf("QueryAuditLogs(filtered): %v", err)
	}
	if filtered.Total != 2 || len(filtered.Items) != 1 || filtered.Items[0].FilterSummary != "second-half-sec" {
		t.Fatalf("unexpected filtered page: total=%d items=%+v", filtered.Total, filtered.Items)
	}
}

