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

// ErrDuplicateSavedQueryName 表示同一用户下已存在同名的已保存查询。
var ErrDuplicateSavedQueryName = errors.New("saved query name already exists")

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

// SavedQuery 表示 SQLite 中按用户严格隔离的已保存筛选查询记录。
type SavedQuery struct {
	ID          int64     `json:"id"`
	UserID      int64     `json:"user_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	FiltersJSON string    `json:"-"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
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
	{
		version: 4,
		name:    "saved_queries_user_isolation_indexes",
		sql: `
CREATE INDEX IF NOT EXISTS idx_saved_queries_user_updated
	ON saved_queries(user_id, updated_at DESC, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS idx_saved_queries_user_name_unique
	ON saved_queries(user_id, name COLLATE NOCASE)
	WHERE user_id IS NOT NULL;
`,
	},
	{
		version: 5,
		name:    "audit_logs_query_indexes",
		sql: `
CREATE INDEX IF NOT EXISTS idx_audit_logs_created_id
	ON audit_logs(created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_actor_created
	ON audit_logs(actor, created_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_action_created
	ON audit_logs(action, created_at DESC, id DESC);
`,
	},
	{
		version: 6,
		name:    "alert_rules_and_events",
		sql: `
CREATE TABLE IF NOT EXISTS alert_rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	name TEXT NOT NULL,
	rule_type TEXT NOT NULL CHECK (rule_type IN ('error_count', 'error_rate', 'keyword')),
	service TEXT NOT NULL DEFAULT '',
	env TEXT NOT NULL DEFAULT '',
	keyword TEXT NOT NULL DEFAULT '',
	window_minutes INTEGER NOT NULL CHECK (window_minutes > 0),
	threshold REAL NOT NULL CHECK (threshold >= 0),
	cooldown_minutes INTEGER NOT NULL DEFAULT 0 CHECK (cooldown_minutes >= 0),
	webhook_url TEXT NOT NULL,
	enabled INTEGER NOT NULL DEFAULT 1,
	last_evaluated_at TEXT NOT NULL DEFAULT '',
	last_triggered_at TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_alert_rules_enabled
	ON alert_rules(enabled, id ASC);

CREATE TABLE IF NOT EXISTS alert_events (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	rule_id INTEGER NOT NULL DEFAULT 0,
	rule_name TEXT NOT NULL DEFAULT '',
	rule_type TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL,
	metric_value REAL NOT NULL DEFAULT 0,
	threshold REAL NOT NULL DEFAULT 0,
	summary TEXT NOT NULL DEFAULT '',
	webhook_status_code INTEGER NOT NULL DEFAULT 0,
	webhook_error TEXT NOT NULL DEFAULT '',
	triggered_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_alert_events_triggered_id
	ON alert_events(triggered_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_alert_events_rule_triggered
	ON alert_events(rule_id, triggered_at DESC, id DESC);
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

// auditTimestampLayout 采用定宽 9 位纳秒 UTC 格式（兼容 time.RFC3339Nano），保证字典序与时间序完全一致。
const auditTimestampLayout = "2006-01-02T15:04:05.000000000Z"

// normalizedAuditCreatedAtExpr 将历史变长 RFC3339Nano 与定宽纳秒格式统一规范为 9 位小数 UTC 文本，
// 确保 SQLite 在时间范围筛选与 created_at DESC 排序时不受 '.' 与 'Z' ASCII 序差异影响。
const normalizedAuditCreatedAtExpr = `CASE
	WHEN instr(created_at, '.') > 0 THEN
		substr(created_at, 1, 19) || '.' || substr(rtrim(substr(created_at, 21), 'Z') || '000000000', 1, 9) || 'Z'
	ELSE
		substr(created_at, 1, 19) || '.000000000Z'
END`

// AuditLogQuery 定义审计日志多维筛选与分页查询参数。
type AuditLogQuery struct {
	Actor  string
	Action string
	Start  *time.Time
	End    *time.Time
	Limit  int
	Offset int
}

// AuditLogQueryResult 定义审计日志分页查询结果与可用筛选项分面。
type AuditLogQueryResult struct {
	Items   []AuditLogEntry
	Total   int
	Actors  []string
	Actions []string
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
		entry.CreatedAt.UTC().Format(auditTimestampLayout),
	)
	if err != nil {
		return fmt.Errorf("insert audit log: %w", err)
	}
	return nil
}

// QueryAuditLogs 按操作人、操作类型与时间范围分页查询审计日志（严格按 created_at DESC, id DESC 倒序）。
func (s *Store) QueryAuditLogs(ctx context.Context, q AuditLogQuery) (*AuditLogQueryResult, error) {
	if s == nil || s.db == nil {
		return &AuditLogQueryResult{
			Items:   []AuditLogEntry{},
			Actors:  []string{},
			Actions: []string{},
		}, nil
	}

	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 200 {
		limit = 200
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}

	conditions := make([]string, 0, 4)
	args := make([]any, 0, 6)

	if actor := strings.TrimSpace(q.Actor); actor != "" {
		conditions = append(conditions, "actor = ?")
		args = append(args, actor)
	}
	if action := strings.TrimSpace(q.Action); action != "" {
		conditions = append(conditions, "action = ?")
		args = append(args, action)
	}
	if q.Start != nil && !q.Start.IsZero() {
		conditions = append(conditions, normalizedAuditCreatedAtExpr+" >= ?")
		args = append(args, q.Start.UTC().Format(auditTimestampLayout))
	}
	if q.End != nil && !q.End.IsZero() {
		conditions = append(conditions, normalizedAuditCreatedAtExpr+" <= ?")
		args = append(args, q.End.UTC().Format(auditTimestampLayout))
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = " WHERE " + strings.Join(conditions, " AND ")
	}

	// 1. 统计符合筛选条件的审计日志总条数
	var total int
	countSQL := "SELECT COUNT(*) FROM audit_logs" + whereClause
	if err := s.db.QueryRowContext(ctx, countSQL, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count audit logs: %w", err)
	}

	// 2. 按时间倒序与主键倒序分页查询明细
	listSQL := `
SELECT id, actor, actor_role, action, resource, filter_summary,
       status_code, result_count, duration_ms, error_code, created_at
FROM audit_logs` + whereClause + `
ORDER BY ` + normalizedAuditCreatedAtExpr + ` DESC, id DESC
LIMIT ? OFFSET ?`
	listArgs := append(append([]any{}, args...), limit, offset)

	rows, err := s.db.QueryContext(ctx, listSQL, listArgs...)
	if err != nil {
		return nil, fmt.Errorf("query filtered audit logs: %w", err)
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
		return nil, fmt.Errorf("iterate filtered audit logs: %w", err)
	}

	// 3. 查询所有可选的操作人与操作类型分面，供前端筛选下拉框使用
	actors, err := s.listDistinctAuditColumn(ctx, "actor")
	if err != nil {
		return nil, err
	}
	actions, err := s.listDistinctAuditColumn(ctx, "action")
	if err != nil {
		return nil, err
	}

	return &AuditLogQueryResult{
		Items:   entries,
		Total:   total,
		Actors:  actors,
		Actions: actions,
	}, nil
}

func (s *Store) listDistinctAuditColumn(ctx context.Context, column string) ([]string, error) {
	// 严格限定白名单列名，防止动态 SQL 拼接风险。
	if column != "actor" && column != "action" {
		return nil, fmt.Errorf("unsupported audit column %q", column)
	}
	query := fmt.Sprintf("SELECT DISTINCT %s FROM audit_logs WHERE %s != '' ORDER BY %s ASC", column, column, column)
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("list distinct audit %s: %w", column, err)
	}
	defer rows.Close()

	values := make([]string, 0)
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("scan distinct audit %s: %w", column, err)
		}
		values = append(values, v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate distinct audit %s: %w", column, err)
	}
	return values, nil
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

// CreateSavedQuery 为指定用户创建一条已保存查询记录；同一用户下名称重复时返回 ErrDuplicateSavedQueryName。
func (s *Store) CreateSavedQuery(ctx context.Context, userID int64, name, description, filtersJSON string) (*SavedQuery, error) {
	if userID <= 0 {
		return nil, fmt.Errorf("user_id must be positive")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("saved query name must not be empty")
	}
	description = strings.TrimSpace(description)
	filtersJSON = strings.TrimSpace(filtersJSON)
	if filtersJSON == "" {
		return nil, fmt.Errorf("filters_json must not be empty")
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.ExecContext(ctx, `
INSERT INTO saved_queries (user_id, name, description, filters_json, is_shared, created_at, updated_at)
VALUES (?, ?, ?, ?, 0, ?, ?)`,
		userID, name, description, filtersJSON, now, now,
	)
	if err != nil {
		if isUniqueConstraintError(err) {
			return nil, fmt.Errorf("create saved query %q: %w", name, ErrDuplicateSavedQueryName)
		}
		return nil, fmt.Errorf("create saved query %q: %w", name, err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("read created saved query id: %w", err)
	}
	return s.GetSavedQueryByIDForUser(ctx, id, userID)
}

// GetSavedQueryByIDForUser 仅当记录归属于指定 userID 时返回对应已保存查询，确保严格用户隔离。
func (s *Store) GetSavedQueryByIDForUser(ctx context.Context, id, userID int64) (*SavedQuery, error) {
	if id <= 0 || userID <= 0 {
		return nil, nil
	}
	row := s.db.QueryRowContext(ctx, `
SELECT id, user_id, name, description, filters_json, created_at, updated_at
FROM saved_queries
WHERE id = ? AND user_id = ?`, id, userID)
	item, err := scanSavedQueryRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query saved query %d for user %d: %w", id, userID, err)
	}
	return item, nil
}

// ListSavedQueriesByUser 按更新时间与创建时间倒序返回指定用户拥有的全部已保存查询。
func (s *Store) ListSavedQueriesByUser(ctx context.Context, userID int64) ([]SavedQuery, error) {
	if userID <= 0 {
		return []SavedQuery{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, user_id, name, description, filters_json, created_at, updated_at
FROM saved_queries
WHERE user_id = ?
ORDER BY updated_at DESC, created_at DESC, id DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list saved queries for user %d: %w", userID, err)
	}
	defer rows.Close()

	items := make([]SavedQuery, 0)
	for rows.Next() {
		item, err := scanSavedQueryRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan saved query row: %w", err)
		}
		items = append(items, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate saved queries: %w", err)
	}
	return items, nil
}

// DeleteSavedQueryForUser 仅删除归属于指定 userID 的已保存查询；不存在或归属他人时返回 sql.ErrNoRows。
func (s *Store) DeleteSavedQueryForUser(ctx context.Context, id, userID int64) (*SavedQuery, error) {
	if id <= 0 || userID <= 0 {
		return nil, sql.ErrNoRows
	}
	existing, err := s.GetSavedQueryByIDForUser(ctx, id, userID)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, sql.ErrNoRows
	}

	res, err := s.db.ExecContext(ctx, `DELETE FROM saved_queries WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return nil, fmt.Errorf("delete saved query %d for user %d: %w", id, userID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("check deleted saved query rows: %w", err)
	}
	if affected == 0 {
		return nil, sql.ErrNoRows
	}
	return existing, nil
}

func scanSavedQueryRow(scanner rowScanner) (*SavedQuery, error) {
	var (
		item      SavedQuery
		createdAt string
		updatedAt string
	)
	if err := scanner.Scan(
		&item.ID,
		&item.UserID,
		&item.Name,
		&item.Description,
		&item.FiltersJSON,
		&createdAt,
		&updatedAt,
	); err != nil {
		return nil, err
	}
	item.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
	item.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
	return &item, nil
}
