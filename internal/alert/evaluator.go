package alert

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guanjiall/LogLens/internal/logsql"
	"github.com/guanjiall/LogLens/internal/store"
)

// QueryClient 定义告警评估器依赖的 VictoriaLogs 只读聚合查询接口。
type QueryClient interface {
	StatsQuery(ctx context.Context, statsQuery string) ([]map[string]any, error)
	Count(ctx context.Context, countQuery string) (int64, error)
}

// Options 配置告警规则后台周期评估器。
type Options struct {
	Store      *store.Store
	VL         QueryClient
	HTTPClient *http.Client
	Interval   time.Duration
	Logger     *slog.Logger
	Now        func() time.Time
}

// Evaluator 负责周期性评估启用的告警规则、处理静默期防重复触发、发送 Webhook 并记录告警事件。
type Evaluator struct {
	store      *store.Store
	vl         QueryClient
	httpClient *http.Client
	interval   time.Duration
	logger     *slog.Logger
	nowFn      func() time.Time

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// NewEvaluator 构造告警规则评估器实例。
func NewEvaluator(opts Options) *Evaluator {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: DefaultWebhookTimeout}
	}
	return &Evaluator{
		store:      opts.Store,
		vl:         opts.VL,
		httpClient: httpClient,
		interval:   opts.Interval,
		logger:     logger,
		nowFn:      opts.Now,
	}
}

func (e *Evaluator) now() time.Time {
	if e != nil && e.nowFn != nil {
		return e.nowFn().UTC()
	}
	return time.Now().UTC()
}

// Start 在后台协程中启动周期评估循环；当 interval <= 0 时不启动后台轮询。
// 当父 ctx 取消或调用 Stop 时，后台协程将优雅退出且无 goroutine 泄漏。
func (e *Evaluator) Start(ctx context.Context) {
	if e == nil || e.interval <= 0 {
		return
	}

	e.mu.Lock()
	if e.done != nil {
		e.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	e.cancel = cancel
	e.done = done
	e.mu.Unlock()

	go func() {
		defer close(done)
		ticker := time.NewTicker(e.interval)
		defer ticker.Stop()

		e.logger.Info("告警规则周期评估器已启动", "interval", e.interval.String())
		for {
			select {
			case <-runCtx.Done():
				e.logger.Info("告警规则周期评估器已停止")
				return
			case <-ticker.C:
				e.EvaluateOnce(runCtx)
			}
		}
	}()
}

// Stop 主动通知后台评估循环退出并等待协程安全结束。
func (e *Evaluator) Stop() {
	if e == nil {
		return
	}
	e.mu.Lock()
	cancel := e.cancel
	done := e.done
	e.cancel = nil
	e.done = nil
	e.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// EvaluateOnce 执行一轮全部已启用告警规则的评估，供后台定时器与单元测试直接调用。
func (e *Evaluator) EvaluateOnce(ctx context.Context) {
	if e == nil || e.store == nil || e.vl == nil {
		return
	}
	if ctx.Err() != nil {
		return
	}

	rules, err := e.store.ListEnabledAlertRules(ctx)
	if err != nil {
		if ctx.Err() == nil {
			e.logger.Warn("加载已启用告警规则失败", "error", err)
		}
		return
	}

	for i := range rules {
		if ctx.Err() != nil {
			return
		}
		e.evaluateRule(ctx, &rules[i])
	}
}

func (e *Evaluator) evaluateRule(ctx context.Context, rule *store.AlertRule) {
	now := e.now()
	windowDuration := time.Duration(rule.WindowMinutes) * time.Minute
	if windowDuration <= 0 {
		windowDuration = time.Minute
	}
	windowStart := now.Add(-windowDuration)

	metricValue, triggered, summary, err := e.computeRuleMetric(ctx, rule, windowStart, now)
	if err != nil {
		if ctx.Err() == nil {
			e.logger.Warn("评估告警规则失败",
				"rule_id", rule.ID,
				"rule_name", rule.Name,
				"rule_type", rule.RuleType,
				"error", err,
			)
		}
		return
	}

	// 未触发阈值：仅刷新最近评估时间。
	if !triggered {
		if err := e.store.UpdateAlertRuleEvaluation(ctx, rule.ID, now, nil); err != nil && ctx.Err() == nil {
			e.logger.Warn("更新告警规则最近评估时间失败", "rule_id", rule.ID, "error", err)
		}
		return
	}

	// 处于静默期/冷却时间内：抑制重复告警推送，仅刷新最近评估时间。
	if isInCooldown(rule.LastTriggeredAt, rule.CooldownMinutes, now) {
		if err := e.store.UpdateAlertRuleEvaluation(ctx, rule.ID, now, nil); err != nil && ctx.Err() == nil {
			e.logger.Warn("更新静默期内告警规则评估时间失败", "rule_id", rule.ID, "error", err)
		}
		return
	}

	payload := WebhookPayload{
		EventType:       store.AlertEventStatusFiring,
		RuleID:          rule.ID,
		RuleName:        rule.Name,
		RuleType:        rule.RuleType,
		Service:         rule.Service,
		Env:             rule.Env,
		Keyword:         rule.Keyword,
		WindowMinutes:   rule.WindowMinutes,
		MetricValue:     metricValue,
		Threshold:       rule.Threshold,
		Summary:         summary,
		TriggeredAt:     now,
		CooldownMinutes: rule.CooldownMinutes,
	}

	result := SendWebhook(ctx, e.httpClient, rule.WebhookURL, payload)
	status := store.AlertEventStatusFiring
	if !result.Delivered {
		status = store.AlertEventStatusWebhookFailed
	}

	// 记录最近评估时间与最近触发时间（即便推送失败也更新触发时间以遵循冷却期，避免短时间内高频重试轰炸）。
	if err := e.store.UpdateAlertRuleEvaluation(ctx, rule.ID, now, &now); err != nil && ctx.Err() == nil {
		e.logger.Warn("更新告警规则触发时间失败", "rule_id", rule.ID, "error", err)
	}

	if _, err := e.store.RecordAlertEvent(ctx, store.AlertEvent{
		RuleID:            rule.ID,
		RuleName:          rule.Name,
		RuleType:          rule.RuleType,
		Status:            status,
		MetricValue:       metricValue,
		Threshold:         rule.Threshold,
		Summary:           summary,
		WebhookStatusCode: result.StatusCode,
		WebhookError:      result.Error,
		TriggeredAt:       now,
	}); err != nil && ctx.Err() == nil {
		e.logger.Warn("写入告警历史事件失败", "rule_id", rule.ID, "error", err)
	}
}

// SendTestAlert 构造一条合成测试告警载荷并向规则配置的 Webhook 发送 POST 请求，
// 随后将测试发送结果写入 alert_events 历史表。
func (e *Evaluator) SendTestAlert(ctx context.Context, rule *store.AlertRule) (*store.AlertEvent, WebhookResult, error) {
	if rule == nil {
		return nil, WebhookResult{}, fmt.Errorf("alert rule must not be nil")
	}
	now := e.now()
	summary := fmt.Sprintf("测试告警发送：规则「%s」（%s），作用域 %s",
		rule.Name,
		formatRuleTypeCN(rule.RuleType),
		formatRuleScope(rule.Service, rule.Env),
	)

	payload := WebhookPayload{
		EventType:       store.AlertEventStatusTest,
		RuleID:          rule.ID,
		RuleName:        rule.Name,
		RuleType:        rule.RuleType,
		Service:         rule.Service,
		Env:             rule.Env,
		Keyword:         rule.Keyword,
		WindowMinutes:   rule.WindowMinutes,
		MetricValue:     rule.Threshold,
		Threshold:       rule.Threshold,
		Summary:         summary,
		TriggeredAt:     now,
		CooldownMinutes: rule.CooldownMinutes,
	}

	result := SendWebhook(ctx, e.httpClient, rule.WebhookURL, payload)
	status := store.AlertEventStatusTest
	if !result.Delivered {
		status = store.AlertEventStatusWebhookFailed
	}

	ev := &store.AlertEvent{
		RuleID:            rule.ID,
		RuleName:          rule.Name,
		RuleType:          rule.RuleType,
		Status:            status,
		MetricValue:       rule.Threshold,
		Threshold:         rule.Threshold,
		Summary:           summary,
		WebhookStatusCode: result.StatusCode,
		WebhookError:      result.Error,
		TriggeredAt:       now,
	}
	if e != nil && e.store != nil {
		saved, err := e.store.RecordAlertEvent(ctx, *ev)
		if err != nil {
			return nil, result, err
		}
		ev = saved
	}
	return ev, result, nil
}

func (e *Evaluator) computeRuleMetric(
	ctx context.Context,
	rule *store.AlertRule,
	start, end time.Time,
) (metricValue float64, triggered bool, summary string, err error) {
	scope := formatRuleScope(rule.Service, rule.Env)

	switch rule.RuleType {
	case store.AlertRuleTypeErrorCount:
		query, qErr := logsql.BuildAlertErrorStatsQuery(start, end, rule.Service, rule.Env)
		if qErr != nil {
			return 0, false, "", qErr
		}
		rows, qErr := e.vl.StatsQuery(ctx, query)
		if qErr != nil {
			return 0, false, "", qErr
		}
		_, errCount := extractErrorStats(rows)
		val := float64(errCount)
		triggered = val >= rule.Threshold
		summary = fmt.Sprintf("最近 %d 分钟内（%s）ERROR/FATAL 日志数达到 %d 条（阈值 >= %s 条）",
			rule.WindowMinutes, scope, errCount, formatNumber(rule.Threshold))
		return val, triggered, summary, nil

	case store.AlertRuleTypeErrorRate:
		query, qErr := logsql.BuildAlertErrorStatsQuery(start, end, rule.Service, rule.Env)
		if qErr != nil {
			return 0, false, "", qErr
		}
		rows, qErr := e.vl.StatsQuery(ctx, query)
		if qErr != nil {
			return 0, false, "", qErr
		}
		total, errCount := extractErrorStats(rows)
		pct := computeErrorRatePercent(errCount, total)
		roundedPct := math.Round(pct*100) / 100
		triggered = pct >= rule.Threshold
		summary = fmt.Sprintf("最近 %d 分钟内（%s）ERROR/FATAL 占比达到 %.2f%%（%d/%d，阈值 >= %s%%）",
			rule.WindowMinutes, scope, roundedPct, errCount, total, formatNumber(rule.Threshold))
		return roundedPct, triggered, summary, nil

	case store.AlertRuleTypeKeyword:
		query, qErr := logsql.BuildAlertKeywordCountQuery(start, end, rule.Service, rule.Env, rule.Keyword)
		if qErr != nil {
			return 0, false, "", qErr
		}
		count, qErr := e.vl.Count(ctx, query)
		if qErr != nil {
			return 0, false, "", qErr
		}
		if count < 0 {
			count = 0
		}
		val := float64(count)
		triggered = val >= rule.Threshold
		summary = fmt.Sprintf("最近 %d 分钟内（%s）关键词「%s」命中 %d 条日志（阈值 >= %s 条）",
			rule.WindowMinutes, scope, rule.Keyword, count, formatNumber(rule.Threshold))
		return val, triggered, summary, nil

	default:
		return 0, false, "", fmt.Errorf("unsupported alert rule type %q", rule.RuleType)
	}
}

func isInCooldown(lastTriggeredAt *time.Time, cooldownMinutes int, now time.Time) bool {
	if lastTriggeredAt == nil || lastTriggeredAt.IsZero() || cooldownMinutes <= 0 {
		return false
	}
	elapsed := now.UTC().Sub(lastTriggeredAt.UTC())
	return elapsed < time.Duration(cooldownMinutes)*time.Minute
}

func extractErrorStats(rows []map[string]any) (total int64, errorCount int64) {
	if len(rows) == 0 {
		return 0, 0
	}
	row := rows[0]
	total = parseNonNegativeInt64(row["total"])
	errorCount = parseNonNegativeInt64(row["error_count"])
	if total > 0 && errorCount > total {
		errorCount = total
	}
	return total, errorCount
}

// computeErrorRatePercent 计算 [0, 100] 百分比错误率；总日志数为 0 时安全返回 0%。
func computeErrorRatePercent(errorCount, total int64) float64 {
	if total <= 0 || errorCount <= 0 {
		return 0
	}
	if errorCount >= total {
		return 100
	}
	pct := (float64(errorCount) / float64(total)) * 100
	if math.IsNaN(pct) || math.IsInf(pct, 0) {
		return 0
	}
	return pct
}

func parseNonNegativeInt64(v any) int64 {
	var n int64
	switch val := v.(type) {
	case int64:
		n = val
	case int:
		n = int64(val)
	case float64:
		n = int64(val)
	case json.Number:
		if i, err := val.Int64(); err == nil {
			n = i
		} else if f, err := val.Float64(); err == nil {
			n = int64(f)
		}
	case string:
		s := strings.TrimSpace(val)
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			n = i
		} else if f, err := strconv.ParseFloat(s, 64); err == nil {
			n = int64(f)
		}
	}
	if n < 0 {
		return 0
	}
	return n
}

func formatRuleScope(service, env string) string {
	parts := make([]string, 0, 2)
	if strings.TrimSpace(service) != "" {
		parts = append(parts, "服务="+strings.TrimSpace(service))
	}
	if strings.TrimSpace(env) != "" {
		parts = append(parts, "环境="+strings.TrimSpace(env))
	}
	if len(parts) == 0 {
		return "全部服务/环境"
	}
	return strings.Join(parts, ", ")
}

func formatRuleTypeCN(ruleType string) string {
	switch ruleType {
	case store.AlertRuleTypeErrorCount:
		return "ERROR 数量"
	case store.AlertRuleTypeErrorRate:
		return "ERROR 率"
	case store.AlertRuleTypeKeyword:
		return "关键词"
	default:
		return ruleType
	}
}

func formatNumber(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}
