package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// AlertRuleTypeErrorCount 表示按时间窗口内 ERROR/FATAL 日志条数阈值触发的告警规则。
	AlertRuleTypeErrorCount = "error_count"
	// AlertRuleTypeErrorRate 表示按时间窗口内 ERROR/FATAL 占比（百分比 0-100）阈值触发的告警规则。
	AlertRuleTypeErrorRate = "error_rate"
	// AlertRuleTypeKeyword 表示按时间窗口内关键词命中日志条数阈值触发的告警规则。
	AlertRuleTypeKeyword = "keyword"

	// AlertEventStatusFiring 表示周期评估命中阈值且 Webhook 推送成功。
	AlertEventStatusFiring = "firing"
	// AlertEventStatusTest 表示管理员手动测试发送 Webhook 成功。
	AlertEventStatusTest = "test"
	// AlertEventStatusWebhookFailed 表示告警或测试发送时 Webhook 推送失败。
	AlertEventStatusWebhookFailed = "webhook_failed"
)

// AlertRule 表示 SQLite 中持久化的告警规则定义。
type AlertRule struct {
	ID              int64      `json:"id"`
	Name            string     `json:"name"`
	RuleType        string     `json:"rule_type"`
	Service         string     `json:"service"`
	Env             string     `json:"env"`
	Keyword         string     `json:"keyword"`
	WindowMinutes   int        `json:"window_minutes"`
	Threshold       float64    `json:"threshold"`
	CooldownMinutes int        `json:"cooldown_minutes"`
	WebhookURL      string     `json:"webhook_url"`
	Enabled         bool       `json:"enabled"`
	LastEvaluatedAt *time.Time `json:"last_evaluated_at,omitempty"`
	LastTriggeredAt *time.Time `json:"last_triggered_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// AlertEvent 表示 SQLite 中持久化的告警触发或测试发送历史事件。
type AlertEvent struct {
	ID                int64     `json:"id"`
	RuleID            int64     `json:"rule_id"`
	RuleName          string    `json:"rule_name"`
	RuleType          string    `json:"rule_type"`
	Status            string    `json:"status"`
	MetricValue       float64   `json:"metric_value"`
	Threshold         float64   `json:"threshold"`
	Summary           string    `json:"summary"`
	WebhookStatusCode int       `json:"webhook_status_code"`
	WebhookError      string    `json:"webhook_error,omitempty"`
	TriggeredAt       time.Time `json:"triggered_at"`
}

// AlertEventQuery 定义告警历史分页与可选规则 ID 筛选参数。
type AlertEventQuery struct {
	RuleID *int64
	Limit  int
	Offset int
}

// AlertEventQueryResult 定义告警历史分页查询结果。
type AlertEventQueryResult struct {
	Items []AlertEvent
	Total int
}

// CreateAlertRule 在 SQLite 中新建一条告警规则记录。
func (s *Store) CreateAlertRule(ctx context.Context, rule AlertRule) (*AlertRule, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("store is not initialized")
	}
	now := time.Now().UTC().Format(auditTimestampLayout)
	enabledInt := boolToInt(rule.Enabled)

	res, err := s.db.ExecContext(ctx, `
INSERT INTO alert_rules (
	name, rule_type, service, env, keyword,
	window_minutes, threshold, cooldown_minutes, webhook_url, enabled,
	last_evaluated_at, last_triggered_at, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, ?)`,
		strings.TrimSpace(rule.Name),
		strings.TrimSpace(rule.RuleType),
		strings.TrimSpace(rule.Service),
		strings.TrimSpace(rule.Env),
		strings.TrimSpace(rule.Keyword),
		rule.WindowMinutes,
		rule.Threshold,
		rule.CooldownMinutes,
		strings.TrimSpace(rule.WebhookURL),
		enabledInt,
		now,
		now,
	)
	if err != nil {
		return nil, fmt.Errorf("create alert rule: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("read created alert rule id: %w", err)
	}
	return s.GetAlertRuleByID(ctx, id)
}

// GetAlertRuleByID 按主键 ID 查询单条告警规则，不存在时返回 (nil, nil)。
func (s *Store) GetAlertRuleByID(ctx context.Context, id int64) (*AlertRule, error) {
	if s == nil || s.db == nil || id <= 0 {
		return nil, nil
	}
	row := s.db.QueryRowContext(ctx, `
SELECT id, name, rule_type, service, env, keyword,
       window_minutes, threshold, cooldown_minutes, webhook_url, enabled,
       last_evaluated_at, last_triggered_at, created_at, updated_at
FROM alert_rules
WHERE id = ?`, id)
	item, err := scanAlertRuleRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("query alert rule %d: %w", id, err)
	}
	return item, nil
}

// ListAlertRules 返回全部告警规则（按 ID 倒序，最新创建的排在前）。
func (s *Store) ListAlertRules(ctx context.Context) ([]AlertRule, error) {
	if s == nil || s.db == nil {
		return []AlertRule{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, rule_type, service, env, keyword,
       window_minutes, threshold, cooldown_minutes, webhook_url, enabled,
       last_evaluated_at, last_triggered_at, created_at, updated_at
FROM alert_rules
ORDER BY id DESC`)
	if err != nil {
		return nil, fmt.Errorf("list alert rules: %w", err)
	}
	defer rows.Close()

	items := make([]AlertRule, 0)
	for rows.Next() {
		item, err := scanAlertRuleRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan alert rule row: %w", err)
		}
		items = append(items, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate alert rules: %w", err)
	}
	return items, nil
}

// ListEnabledAlertRules 返回所有处于启用状态的告警规则（按 ID 升序，供后台周期评估器遍历）。
func (s *Store) ListEnabledAlertRules(ctx context.Context) ([]AlertRule, error) {
	if s == nil || s.db == nil {
		return []AlertRule{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, name, rule_type, service, env, keyword,
       window_minutes, threshold, cooldown_minutes, webhook_url, enabled,
       last_evaluated_at, last_triggered_at, created_at, updated_at
FROM alert_rules
WHERE enabled = 1
ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list enabled alert rules: %w", err)
	}
	defer rows.Close()

	items := make([]AlertRule, 0)
	for rows.Next() {
		item, err := scanAlertRuleRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan enabled alert rule row: %w", err)
		}
		items = append(items, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate enabled alert rules: %w", err)
	}
	return items, nil
}

// UpdateAlertRule 按 ID 全量更新告警规则配置；不存在时返回 sql.ErrNoRows。
func (s *Store) UpdateAlertRule(ctx context.Context, rule AlertRule) (*AlertRule, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("store is not initialized")
	}
	if rule.ID <= 0 {
		return nil, sql.ErrNoRows
	}
	now := time.Now().UTC().Format(auditTimestampLayout)
	res, err := s.db.ExecContext(ctx, `
UPDATE alert_rules
SET name = ?, rule_type = ?, service = ?, env = ?, keyword = ?,
    window_minutes = ?, threshold = ?, cooldown_minutes = ?, webhook_url = ?, enabled = ?,
    updated_at = ?
WHERE id = ?`,
		strings.TrimSpace(rule.Name),
		strings.TrimSpace(rule.RuleType),
		strings.TrimSpace(rule.Service),
		strings.TrimSpace(rule.Env),
		strings.TrimSpace(rule.Keyword),
		rule.WindowMinutes,
		rule.Threshold,
		rule.CooldownMinutes,
		strings.TrimSpace(rule.WebhookURL),
		boolToInt(rule.Enabled),
		now,
		rule.ID,
	)
	if err != nil {
		return nil, fmt.Errorf("update alert rule %d: %w", rule.ID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("check updated alert rule rows: %w", err)
	}
	if affected == 0 {
		return nil, sql.ErrNoRows
	}
	return s.GetAlertRuleByID(ctx, rule.ID)
}

// SetAlertRuleEnabled 切换告警规则启用状态；不存在时返回 sql.ErrNoRows。
func (s *Store) SetAlertRuleEnabled(ctx context.Context, id int64, enabled bool) (*AlertRule, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("store is not initialized")
	}
	if id <= 0 {
		return nil, sql.ErrNoRows
	}
	now := time.Now().UTC().Format(auditTimestampLayout)
	res, err := s.db.ExecContext(ctx, `
UPDATE alert_rules
SET enabled = ?, updated_at = ?
WHERE id = ?`,
		boolToInt(enabled),
		now,
		id,
	)
	if err != nil {
		return nil, fmt.Errorf("toggle alert rule %d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("check toggled alert rule rows: %w", err)
	}
	if affected == 0 {
		return nil, sql.ErrNoRows
	}
	return s.GetAlertRuleByID(ctx, id)
}

// DeleteAlertRule 删除指定告警规则并返回被删记录快照；不存在时返回 sql.ErrNoRows。
func (s *Store) DeleteAlertRule(ctx context.Context, id int64) (*AlertRule, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("store is not initialized")
	}
	if id <= 0 {
		return nil, sql.ErrNoRows
	}
	existing, err := s.GetAlertRuleByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, sql.ErrNoRows
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM alert_rules WHERE id = ?`, id)
	if err != nil {
		return nil, fmt.Errorf("delete alert rule %d: %w", id, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return nil, fmt.Errorf("check deleted alert rule rows: %w", err)
	}
	if affected == 0 {
		return nil, sql.ErrNoRows
	}
	return existing, nil
}

// UpdateAlertRuleEvaluation 更新告警规则的最近评估时间与可选的最近触发时间。
func (s *Store) UpdateAlertRuleEvaluation(ctx context.Context, id int64, evaluatedAt time.Time, triggeredAt *time.Time) error {
	if s == nil || s.db == nil || id <= 0 {
		return nil
	}
	evalStr := evaluatedAt.UTC().Format(auditTimestampLayout)
	if triggeredAt != nil && !triggeredAt.IsZero() {
		trigStr := triggeredAt.UTC().Format(auditTimestampLayout)
		_, err := s.db.ExecContext(ctx, `
UPDATE alert_rules
SET last_evaluated_at = ?, last_triggered_at = ?
WHERE id = ?`,
			evalStr, trigStr, id,
		)
		if err != nil {
			return fmt.Errorf("update alert rule %d evaluation and trigger time: %w", id, err)
		}
		return nil
	}

	_, err := s.db.ExecContext(ctx, `
UPDATE alert_rules
SET last_evaluated_at = ?
WHERE id = ?`,
		evalStr, id,
	)
	if err != nil {
		return fmt.Errorf("update alert rule %d evaluation time: %w", id, err)
	}
	return nil
}

// RecordAlertEvent 向 SQLite 写入一条告警触发或测试发送事件记录。
func (s *Store) RecordAlertEvent(ctx context.Context, ev AlertEvent) (*AlertEvent, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("store is not initialized")
	}
	if ev.TriggeredAt.IsZero() {
		ev.TriggeredAt = time.Now().UTC()
	} else {
		ev.TriggeredAt = ev.TriggeredAt.UTC()
	}

	res, err := s.db.ExecContext(ctx, `
INSERT INTO alert_events (
	rule_id, rule_name, rule_type, status,
	metric_value, threshold, summary,
	webhook_status_code, webhook_error, triggered_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.RuleID,
		strings.TrimSpace(ev.RuleName),
		strings.TrimSpace(ev.RuleType),
		strings.TrimSpace(ev.Status),
		ev.MetricValue,
		ev.Threshold,
		strings.TrimSpace(ev.Summary),
		ev.WebhookStatusCode,
		strings.TrimSpace(ev.WebhookError),
		ev.TriggeredAt.Format(auditTimestampLayout),
	)
	if err != nil {
		return nil, fmt.Errorf("insert alert event: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, fmt.Errorf("read created alert event id: %w", err)
	}
	ev.ID = id
	return &ev, nil
}

// QueryAlertEvents 按时间倒序（triggered_at DESC, id DESC）分页查询告警历史，支持按 rule_id 过滤。
func (s *Store) QueryAlertEvents(ctx context.Context, q AlertEventQuery) (*AlertEventQueryResult, error) {
	if s == nil || s.db == nil {
		return &AlertEventQueryResult{Items: []AlertEvent{}}, nil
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

	whereClause := ""
	args := make([]any, 0, 3)
	if q.RuleID != nil && *q.RuleID > 0 {
		whereClause = " WHERE rule_id = ?"
		args = append(args, *q.RuleID)
	}

	var total int
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM alert_events"+whereClause, args...).Scan(&total); err != nil {
		return nil, fmt.Errorf("count alert events: %w", err)
	}

	listSQL := `
SELECT id, rule_id, rule_name, rule_type, status,
       metric_value, threshold, summary,
       webhook_status_code, webhook_error, triggered_at
FROM alert_events` + whereClause + `
ORDER BY triggered_at DESC, id DESC
LIMIT ? OFFSET ?`
	listArgs := append(append([]any{}, args...), limit, offset)

	rows, err := s.db.QueryContext(ctx, listSQL, listArgs...)
	if err != nil {
		return nil, fmt.Errorf("query alert events: %w", err)
	}
	defer rows.Close()

	items := make([]AlertEvent, 0)
	for rows.Next() {
		var (
			ev          AlertEvent
			triggeredAt string
		)
		if err := rows.Scan(
			&ev.ID, &ev.RuleID, &ev.RuleName, &ev.RuleType, &ev.Status,
			&ev.MetricValue, &ev.Threshold, &ev.Summary,
			&ev.WebhookStatusCode, &ev.WebhookError, &triggeredAt,
		); err != nil {
			return nil, fmt.Errorf("scan alert event row: %w", err)
		}
		ev.TriggeredAt, _ = time.Parse(time.RFC3339Nano, triggeredAt)
		items = append(items, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate alert events: %w", err)
	}

	return &AlertEventQueryResult{
		Items: items,
		Total: total,
	}, nil
}

func scanAlertRuleRow(scanner rowScanner) (*AlertRule, error) {
	var (
		rule            AlertRule
		enabledInt      int
		lastEvaluatedAt string
		lastTriggeredAt string
		createdAt       string
		updatedAt       string
	)
	if err := scanner.Scan(
		&rule.ID, &rule.Name, &rule.RuleType, &rule.Service, &rule.Env, &rule.Keyword,
		&rule.WindowMinutes, &rule.Threshold, &rule.CooldownMinutes, &rule.WebhookURL, &enabledInt,
		&lastEvaluatedAt, &lastTriggeredAt, &createdAt, &updatedAt,
	); err != nil {
		return nil, err
	}
	rule.Enabled = enabledInt == 1
	if strings.TrimSpace(lastEvaluatedAt) != "" {
		if t, err := time.Parse(time.RFC3339Nano, lastEvaluatedAt); err == nil {
			rule.LastEvaluatedAt = &t
		}
	}
	if strings.TrimSpace(lastTriggeredAt) != "" {
		if t, err := time.Parse(time.RFC3339Nano, lastTriggeredAt); err == nil {
			rule.LastTriggeredAt = &t
		}
	}
	rule.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
	rule.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
	return &rule, nil
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
