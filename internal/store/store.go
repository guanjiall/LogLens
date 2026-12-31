package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	RoleAdmin  = "admin"
	RoleViewer = "viewer"

	DefaultLocalViewer = "local-viewer"
	DefaultLocalAdmin  = "local-admin"
)

// ErrDuplicateUsername 表示创建用户时用户名已存在冲突。
var ErrDuplicateUsername = errors.New("username already exists")

// User 表示 SQLite 中的本地 LogLens 用户/操作者记录。
type User struct {
	ID           int64      `json:"id"`
	Username     string     `json:"username"`
	DisplayName  string     `json:"display_name"`
	PasswordHash string     `json:"-"`
	Role         string     `json:"role"`
	Enabled      bool       `json:"enabled"`
	IsActive     bool       `json:"is_active"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
	LastLoginAt  *time.Time `json:"last_login_at,omitempty"`
}

// Session 表示 SQLite 中持久化的登录会话记录（仅存储 Token 的 SHA-256 哈希，不存明文）。
type Session struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"user_id"`
	TokenHash string    `json:"-"`
	IP        string    `json:"ip,omitempty"`
	UserAgent string    `json:"user_agent,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

// ActiveSession 表示联表查询得到的活跃会话及其关联用户摘要（绝不序列化 TokenHash）。
type ActiveSession struct {
	ID          int64     `json:"id"`
	UserID      int64     `json:"user_id"`
	Username    string    `json:"username"`
	DisplayName string    `json:"display_name"`
	Role        string    `json:"role"`
	TokenHash   string    `json:"-"`
	IP          string    `json:"ip,omitempty"`
	UserAgent   string    `json:"user_agent,omitempty"`
	ExpiresAt   time.Time `json:"expires_at"`
	CreatedAt   time.Time `json:"created_at"`
}

// AuditLogEntry 表示写入 SQLite 的可审计操作记录（例如日志检索）。
type AuditLogEntry struct {
	ID            int64     `json:"id"`
	Actor         string    `json:"actor"`
	ActorRole     string    `json:"actor_role"`
	Action        string    `json:"action"`
	Resource      string    `json:"resource"`
	FilterSummary string    `json:"filter_summary"`
	StatusCode    int       `json:"status_code"`
	ResultCount   int       `json:"result_count"`
	DurationMS    int64     `json:"duration_ms"`
	ErrorCode     string    `json:"error_code,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// Store 提供纯 Go SQLite 持久化能力，用于管理用户、已保存查询、审计日志与系统设置。
type Store struct {
	db *sql.DB
}

type migration struct {
	version int
	name    string
	sql     string
}

var migrations = []migration{
	{
		version: 1,
		name:    "initial_phase1_schema",
		sql: `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	username TEXT NOT NULL UNIQUE,
	display_name TEXT NOT NULL DEFAULT '',
	role TEXT NOT NULL CHECK (role IN ('admin', 'viewer')),
	is_active INTEGER NOT NULL DEFAULT 1,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS saved_queries (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER,
	name TEXT NOT NULL,
	description TEXT NOT NULL DEFAULT '',
	filters_json TEXT NOT NULL,
	is_shared INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	actor TEXT NOT NULL,
	actor_role TEXT NOT NULL,
	action TEXT NOT NULL,
	resource TEXT NOT NULL DEFAULT '',
	filter_summary TEXT NOT NULL DEFAULT '',
	status_code INTEGER NOT NULL DEFAULT 200,
	result_count INTEGER NOT NULL DEFAULT 0,
	duration_ms INTEGER NOT NULL DEFAULT 0,
	error_code TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_audit_logs_created_at ON audit_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_action ON audit_logs(action);

CREATE TABLE IF NOT EXISTS settings (
	key TEXT PRIMARY KEY,
	value TEXT NOT NULL,
	updated_at TEXT NOT NULL
);
`,
	},
	{
		version: 2,
		name:    "auth_users_and_sessions",
		sql: `
ALTER TABLE users ADD COLUMN password_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN enabled INTEGER NOT NULL DEFAULT 1;
ALTER TABLE users ADD COLUMN last_login_at TEXT NOT NULL DEFAULT '';
UPDATE users SET enabled = is_active;

CREATE TABLE IF NOT EXISTS sessions (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL,
	token_hash TEXT NOT NULL UNIQUE,
	expires_at TEXT NOT NULL,
	created_at TEXT NOT NULL,
	FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_sessions_user_id ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires_at ON sessions(expires_at);
`,
	},
	{
		version: 3,
		name:    "sessions_client_metadata",
		sql: `
ALTER TABLE sessions ADD COLUMN ip TEXT NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN user_agent TEXT NOT NULL DEFAULT '';
`,
	},
}

// Open 初始化位于 dbPath 的 SQLite 数据库，配置安全 pragma 参数，
// 执行幂等的 Schema 迁移，并写入默认本地 Phase 1 POC 角色账号。
func Open(dbPath string) (*Store, error) {
	dbPath = strings.TrimSpace(dbPath)
	if dbPath == "" {
		return nil, fmt.Errorf("sqlite path must not be empty")
	}

	isMemory := dbPath == ":memory:" || strings.HasPrefix(dbPath, "file::memory:")
	if !isMemory {
		dir := filepath.Dir(dbPath)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				return nil, fmt.Errorf("create sqlite parent dir %q: %w", dir, err)
			}
		}
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite database: %w", err)
	}

	// SQLite 在进程内使用单连接写入最为稳定，
	// 同时可保证 :memory: 内存数据库在多次查询之间保持存活。
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite database: %w", err)
	}

	if _, err := db.ExecContext(ctx, `PRAGMA foreign_keys = ON; PRAGMA busy_timeout = 5000;`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("configure sqlite pragmas: %w", err)
	}
	if !isMemory {
		if _, err := db.ExecContext(ctx, `PRAGMA journal_mode = WAL;`); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("enable sqlite WAL mode: %w", err)
		}
	}

	s := &Store{db: db}
	if err := s.migrate(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	if err := s.seedDefaults(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}

	return s, nil
}

// Close 关闭底层 SQLite 数据库连接。
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS schema_migrations (
	version INTEGER PRIMARY KEY,
	name TEXT NOT NULL,
	applied_at TEXT NOT NULL
);`); err != nil {
		return fmt.Errorf("create schema_migrations table: %w", err)
	}

	for _, m := range migrations {
		var exists int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM schema_migrations WHERE version = ?`, m.version).Scan(&exists)
		if err == nil {
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("check migration %d: %w", m.version, err)
		}

		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %d: %w", m.version, err)
		}
		if _, err := tx.ExecContext(ctx, m.sql); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("apply migration %d (%s): %w", m.version, m.name, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)`,
			m.version, m.name, time.Now().UTC().Format(time.RFC3339Nano),
		); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("record migration %d: %w", m.version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %d: %w", m.version, err)
		}
	}

	return nil
}

func (s *Store) seedDefaults(ctx context.Context) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	defaults := []struct {
		username    string
		displayName string
		role        string
	}{
		{DefaultLocalAdmin, "Local Admin", RoleAdmin},
		{DefaultLocalViewer, "Local Viewer", RoleViewer},
	}

	for _, u := range defaults {
		if _, err := s.db.ExecContext(ctx, `
INSERT OR IGNORE INTO users (username, display_name, password_hash, role, enabled, is_active, created_at, updated_at, last_login_at)
VALUES (?, ?, '', ?, 1, 1, ?, ?, '')`,
			u.username, u.displayName, u.role, now, now,
		); err != nil {
			return fmt.Errorf("seed default user %q: %w", u.username, err)
		}
	}

	return nil
}

// BootstrapAdmin 在数据库中按用户名幂等创建初始管理员账号；
// 若该用户名已存在则不做任何覆盖，返回 created=false。
func (s *Store) BootstrapAdmin(ctx context.Context, username, passwordHash string) (bool, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return false, fmt.Errorf("admin username must not be empty")
	}
	if strings.TrimSpace(passwordHash) == "" {
		return false, fmt.Errorf("admin password hash must not be empty")
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
INSERT OR IGNORE INTO users (
	username, display_name, password_hash, role, enabled, is_active, created_at, updated_at, last_login_at
) VALUES (?, ?, ?, ?, 1, 1, ?, ?, '')`,
		username, username, passwordHash, RoleAdmin, now, now,
	)
	if err != nil {
		return false, fmt.Errorf("bootstrap admin user %q: %w", username, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check bootstrap admin rows affected: %w", err)
	}
	return affected > 0, nil
}

// CreateUser 在 SQLite 中创建新的本地认证用户（密码哈希须由调用方使用 bcrypt 等安全算法生成）。
func (s *Store) CreateUser(ctx context.Context, username, displayName, passwordHash, role string, enabled bool) (*User, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, fmt.Errorf("username must not be empty")
	}
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = username
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if role != RoleAdmin && role != RoleViewer {
		return nil, fmt.Errorf("invalid role %q", role)
	}

	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
INSERT INTO users (
	username, display_name, password_hash, role, enabled, is_active, created_at, updated_at, last_login_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, '')`,
		username, displayName, passwordHash, role, enabledInt, enabledInt, now, now,
	)
	if err != nil {
		if isUniqueConstraintError(err) {
			return nil, fmt.Errorf("create user %q: %w", username, ErrDuplicateUsername)
		}
		return nil, fmt.Errorf("create user %q: %w", username, err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("read created user id: %w", err)
	}
	return s.GetUserByID(ctx, id)
}

// GetUserByUsername 按用户名查询本地用户记录。
func (s *Store) GetUserByUsername(ctx context.Context, username string) (*User, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, username, display_name, password_hash, role, enabled, created_at, updated_at, last_login_at
FROM users WHERE username = ?`, strings.TrimSpace(username))
	u, err := scanUserRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query user %q: %w", username, err)
	}
	return u, nil
}

// GetUserByID 按主键 ID 查询本地用户记录。
func (s *Store) GetUserByID(ctx context.Context, id int64) (*User, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT id, username, display_name, password_hash, role, enabled, created_at, updated_at, last_login_at
FROM users WHERE id = ?`, id)
	u, err := scanUserRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query user id %d: %w", id, err)
	}
	return u, nil
}

// ListUsers 返回所有本地用户列表（按 ID 升序，JSON 序列化时不会输出密码哈希）。
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT id, username, display_name, password_hash, role, enabled, created_at, updated_at, last_login_at
FROM users ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	users := make([]User, 0)
	for rows.Next() {
		u, err := scanUserRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan user row: %w", err)
		}
		users = append(users, *u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate users: %w", err)
	}
	return users, nil
}

// SetUserEnabled 启用或禁用指定用户账号（同时同步 enabled 与 is_active 字段）。
func (s *Store) SetUserEnabled(ctx context.Context, username string, enabled bool) error {
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
UPDATE users SET enabled = ?, is_active = ?, updated_at = ? WHERE username = ?`,
		enabledInt, enabledInt, now, strings.TrimSpace(username),
	)
	if err != nil {
		return fmt.Errorf("update user %q enabled state: %w", username, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("check updated user rows: %w", err)
	}
	if affected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// SetUserEnabledByID 按用户 ID 启用或禁用账号（同步 enabled 与 is_active）；
// 当禁用账号时在同一事务中立即销毁该用户的全部活跃会话，并返回更新后的用户与清理的会话数。
func (s *Store) SetUserEnabledByID(ctx context.Context, userID int64, enabled bool) (*User, int64, error) {
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("begin update user enabled tx: %w", err)
	}

	res, err := tx.ExecContext(ctx, `
UPDATE users SET enabled = ?, is_active = ?, updated_at = ? WHERE id = ?`,
		enabledInt, enabledInt, now, userID,
	)
	if err != nil {
		_ = tx.Rollback()
		return nil, 0, fmt.Errorf("update user %d enabled state: %w", userID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return nil, 0, fmt.Errorf("check updated user rows: %w", err)
	}
	if affected == 0 {
		_ = tx.Rollback()
		return nil, 0, sql.ErrNoRows
	}

	var revokedSessions int64
	if !enabled {
		delRes, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
		if err != nil {
			_ = tx.Rollback()
			return nil, 0, fmt.Errorf("revoke sessions for disabled user %d: %w", userID, err)
		}
		if n, rowsErr := delRes.RowsAffected(); rowsErr == nil {
			revokedSessions = n
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, 0, fmt.Errorf("commit update user enabled tx: %w", err)
	}

	updatedUser, err := s.GetUserByID(ctx, userID)
	if err != nil {
		return nil, revokedSessions, err
	}
	return updatedUser, revokedSessions, nil
}

// UpdateUserPasswordByID 更新指定用户的密码哈希与 updated_at；
// 当 revokeAllSessions 为 true 时会销毁该用户的全部会话；
// 当 revokeAllSessions 为 false 且 keepTokenHash 非空时，会保留当前会话并清理该用户的其他会话。
func (s *Store) UpdateUserPasswordByID(ctx context.Context, userID int64, passwordHash string, revokeAllSessions bool, keepTokenHash string) (int64, error) {
	if strings.TrimSpace(passwordHash) == "" {
		return 0, fmt.Errorf("password hash must not be empty")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin update user password tx: %w", err)
	}

	res, err := tx.ExecContext(ctx, `
UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		passwordHash, now, userID,
	)
	if err != nil {
		_ = tx.Rollback()
		return 0, fmt.Errorf("update password for user %d: %w", userID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		_ = tx.Rollback()
		return 0, fmt.Errorf("check updated password rows: %w", err)
	}
	if affected == 0 {
		_ = tx.Rollback()
		return 0, sql.ErrNoRows
	}

	var revokedSessions int64
	if revokeAllSessions {
		delRes, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
		if err != nil {
			_ = tx.Rollback()
			return 0, fmt.Errorf("revoke all sessions for user %d: %w", userID, err)
		}
		if n, rowsErr := delRes.RowsAffected(); rowsErr == nil {
			revokedSessions = n
		}
	} else if strings.TrimSpace(keepTokenHash) != "" {
		delRes, err := tx.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`, userID, keepTokenHash)
		if err != nil {
			_ = tx.Rollback()
			return 0, fmt.Errorf("revoke other sessions for user %d: %w", userID, err)
		}
		if n, rowsErr := delRes.RowsAffected(); rowsErr == nil {
			revokedSessions = n
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit update user password tx: %w", err)
	}
	return revokedSessions, nil
}

// UpdateUserLastLogin 更新用户的最近登录时间与更新时间。
func (s *Store) UpdateUserLastLogin(ctx context.Context, userID int64, at time.Time) error {
	ts := at.UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `
UPDATE users SET last_login_at = ?, updated_at = ? WHERE id = ?`,
		ts, ts, userID,
	)
	if err != nil {
		return fmt.Errorf("update last_login_at for user %d: %w", userID, err)
	}
	return nil
}

// CreateSession 在 SQLite 中创建新的登录会话（tokenHash 必须为哈希摘要，严禁存储明文 Token）。
func (s *Store) CreateSession(ctx context.Context, userID int64, tokenHash string, createdAt, expiresAt time.Time) error {
	return s.CreateSessionWithMeta(ctx, userID, tokenHash, "", "", createdAt, expiresAt)
}

// CreateSessionWithMeta 创建包含来源 IP 与 User-Agent 元数据的登录会话（仅存 Token 哈希）。
func (s *Store) CreateSessionWithMeta(ctx context.Context, userID int64, tokenHash, ip, userAgent string, createdAt, expiresAt time.Time) error {
	if strings.TrimSpace(tokenHash) == "" {
		return fmt.Errorf("session token hash must not be empty")
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO sessions (user_id, token_hash, ip, user_agent, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		userID,
		tokenHash,
		strings.TrimSpace(ip),
		strings.TrimSpace(userAgent),
		expiresAt.UTC().Format(time.RFC3339Nano),
		createdAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	return nil
}

// GetSessionWithUser 根据 Token 哈希联表查询会话及其关联的用户信息。
func (s *Store) GetSessionWithUser(ctx context.Context, tokenHash string) (*Session, *User, error) {
	var (
		sess          Session
		u             User
		sessExpiresAt string
		sessCreatedAt string
		enabledInt    int
		userCreatedAt string
		userUpdatedAt string
		lastLoginAt   string
	)
	err := s.db.QueryRowContext(ctx, `
SELECT s.id, s.user_id, s.token_hash, s.ip, s.user_agent, s.expires_at, s.created_at,
       u.id, u.username, u.display_name, u.password_hash, u.role, u.enabled, u.created_at, u.updated_at, u.last_login_at
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.token_hash = ?`, tokenHash).Scan(
		&sess.ID, &sess.UserID, &sess.TokenHash, &sess.IP, &sess.UserAgent, &sessExpiresAt, &sessCreatedAt,
		&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &enabledInt, &userCreatedAt, &userUpdatedAt, &lastLoginAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("query session with user: %w", err)
	}
	sess.ExpiresAt, _ = time.Parse(time.RFC3339Nano, sessExpiresAt)
	sess.CreatedAt, _ = time.Parse(time.RFC3339Nano, sessCreatedAt)
	u.Enabled = enabledInt == 1
	u.IsActive = u.Enabled
	u.CreatedAt, _ = time.Parse(time.RFC3339Nano, userCreatedAt)
	u.UpdatedAt, _ = time.Parse(time.RFC3339Nano, userUpdatedAt)
	if strings.TrimSpace(lastLoginAt) != "" {
		if t, parseErr := time.Parse(time.RFC3339Nano, lastLoginAt); parseErr == nil {
			u.LastLoginAt = &t
		}
	}
	return &sess, &u, nil
}

// ListActiveSessions 返回所有未过期的活跃会话（按创建时间倒序）。
func (s *Store) ListActiveSessions(ctx context.Context, now time.Time) ([]ActiveSession, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT s.id, s.user_id, u.username, u.display_name, u.role, s.token_hash, s.ip, s.user_agent, s.expires_at, s.created_at
FROM sessions s
JOIN users u ON u.id = s.user_id
ORDER BY s.created_at DESC, s.id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list active sessions: %w", err)
	}
	defer rows.Close()

	nowUTC := now.UTC()
	items := make([]ActiveSession, 0)
	for rows.Next() {
		var (
			item      ActiveSession
			expiresAt string
			createdAt string
		)
		if err := rows.Scan(
			&item.ID, &item.UserID, &item.Username, &item.DisplayName, &item.Role,
			&item.TokenHash, &item.IP, &item.UserAgent, &expiresAt, &createdAt,
		); err != nil {
			return nil, fmt.Errorf("scan active session row: %w", err)
		}
		item.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expiresAt)
		item.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
		// 在 Go 侧精确比较 UTC 时间，避免 RFC3339Nano 变长纳秒字符串字典序误差
		if !item.ExpiresAt.After(nowUTC) {
			continue
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active sessions: %w", err)
	}
	return items, nil
}

// GetSessionByID 按会话 ID 查询会话及其关联用户摘要。
func (s *Store) GetSessionByID(ctx context.Context, sessionID int64) (*ActiveSession, error) {
	var (
		item      ActiveSession
		expiresAt string
		createdAt string
	)
	err := s.db.QueryRowContext(ctx, `
SELECT s.id, s.user_id, u.username, u.display_name, u.role, s.token_hash, s.ip, s.user_agent, s.expires_at, s.created_at
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.id = ?`, sessionID).Scan(
		&item.ID, &item.UserID, &item.Username, &item.DisplayName, &item.Role,
		&item.TokenHash, &item.IP, &item.UserAgent, &expiresAt, &createdAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query session id %d: %w", sessionID, err)
	}
	item.ExpiresAt, _ = time.Parse(time.RFC3339Nano, expiresAt)
	item.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
	return &item, nil
}

// DeleteSessionByID 按会话主键 ID 强制销毁单个会话，返回是否实际删除了记录。
func (s *Store) DeleteSessionByID(ctx context.Context, sessionID int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE id = ?`, sessionID)
	if err != nil {
		return false, fmt.Errorf("delete session id %d: %w", sessionID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("check deleted session rows: %w", err)
	}
	return affected > 0, nil
}

// DeleteSessionsByUserID 强制销毁指定用户的全部会话，返回删除条数。
func (s *Store) DeleteSessionsByUserID(ctx context.Context, userID int64) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE user_id = ?`, userID)
	if err != nil {
		return 0, fmt.Errorf("delete sessions for user %d: %w", userID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("check deleted user sessions rows: %w", err)
	}
	return affected, nil
}

func isUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint failed") || strings.Contains(msg, "constraint failed: UNIQUE")
}

// DeleteSessionByTokenHash 按 Token 哈希删除指定会话（用于登出或过期清理）。
func (s *Store) DeleteSessionByTokenHash(ctx context.Context, tokenHash string) error {
	if strings.TrimSpace(tokenHash) == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	return nil
}

// DeleteExpiredSessions 清理所有已过期的会话记录。
func (s *Store) DeleteExpiredSessions(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE expires_at <= ?`, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return fmt.Errorf("delete expired sessions: %w", err)
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUserRow(scanner rowScanner) (*User, error) {
	var (
		u           User
		enabledInt  int
		createdAt   string
		updatedAt   string
		lastLoginAt string
	)
	if err := scanner.Scan(
		&u.ID, &u.Username, &u.DisplayName, &u.PasswordHash, &u.Role, &enabledInt, &createdAt, &updatedAt, &lastLoginAt,
	); err != nil {
		return nil, err
	}
	u.Enabled = enabledInt == 1
	u.IsActive = u.Enabled
	u.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
	u.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
	if strings.TrimSpace(lastLoginAt) != "" {
		if t, parseErr := time.Parse(time.RFC3339Nano, lastLoginAt); parseErr == nil {
			u.LastLoginAt = &t
		}
	}
	return &u, nil
}

// RecordAuditLog 向 SQLite 插入一条新的审计日志记录。
func (s *Store) RecordAuditLog(ctx context.Context, entry AuditLogEntry) error {
	if s == nil || s.db == nil {
		return nil
	}
	if strings.TrimSpace(entry.Actor) == "" {
		entry.Actor = DefaultLocalViewer
	}
	if strings.TrimSpace(entry.ActorRole) == "" {
		entry.ActorRole = RoleViewer
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}

	_, err := s.db.ExecContext(ctx, `
INSERT INTO audit_logs (
	actor, actor_role, action, resource, filter_summary,
	status_code, result_count, duration_ms, error_code, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.Actor,
		entry.ActorRole,
		entry.Action,
		entry.Resource,
		entry.FilterSummary,
		entry.StatusCode,
		entry.ResultCount,
		entry.DurationMS,
		entry.ErrorCode,
		entry.CreatedAt.UTC().Format(time.RFC3339Nano),
	)
	if err != nil {
		return fmt.Errorf("insert audit log: %w", err)
	}
	return nil
}

// ListAuditLogs 返回最近的审计日志记录（按时间倒序）。
func (s *Store) ListAuditLogs(ctx context.Context, limit int) ([]AuditLogEntry, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}

	rows, err := s.db.QueryContext(ctx, `
SELECT id, actor, actor_role, action, resource, filter_summary,
       status_code, result_count, duration_ms, error_code, created_at
FROM audit_logs
ORDER BY id DESC
LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query audit logs: %w", err)
	}
	defer rows.Close()

	entries := make([]AuditLogEntry, 0)
	for rows.Next() {
		var (
			e         AuditLogEntry
			createdAt string
		)
		if err := rows.Scan(
			&e.ID, &e.Actor, &e.ActorRole, &e.Action, &e.Resource, &e.FilterSummary,
			&e.StatusCode, &e.ResultCount, &e.DurationMS, &e.ErrorCode, &createdAt,
		); err != nil {
			return nil, fmt.Errorf("scan audit log row: %w", err)
		}
		e.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate audit logs: %w", err)
	}
	return entries, nil
}

// SetSetting 在 SQLite 中插入或更新一条键值配置。
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("setting key must not be empty")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `
INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, now,
	)
	if err != nil {
		return fmt.Errorf("upsert setting %q: %w", key, err)
	}
	return nil
}

// GetSetting 按键名查询系统配置值。
func (s *Store) GetSetting(ctx context.Context, key string) (string, bool, error) {
	var val string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = ?`, strings.TrimSpace(key)).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("query setting %q: %w", key, err)
	}
	return val, true, nil
}
