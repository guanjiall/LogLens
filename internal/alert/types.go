package alert

import (
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxWebhookURLRunes 限制 Webhook URL 最大字符数，防止异常超长输入。
	MaxWebhookURLRunes = 2048
	// DefaultWebhookTimeout 定义单次 Webhook HTTP POST 的默认超时时间。
	DefaultWebhookTimeout = 8 * time.Second
	// MaxWebhookErrorSnippetBytes 限制非 2xx 响应体错误摘要的读取长度。
	MaxWebhookErrorSnippetBytes = 512
)

// WebhookPayload 定义向外部 Webhook 发送的标准 JSON 告警载荷。
type WebhookPayload struct {
	EventType       string    `json:"event_type"`
	RuleID          int64     `json:"rule_id"`
	RuleName        string    `json:"rule_name"`
	RuleType        string    `json:"rule_type"`
	Service         string    `json:"service,omitempty"`
	Env             string    `json:"env,omitempty"`
	Keyword         string    `json:"keyword,omitempty"`
	WindowMinutes   int       `json:"window_minutes"`
	MetricValue     float64   `json:"metric_value"`
	Threshold       float64   `json:"threshold"`
	Summary         string    `json:"summary"`
	TriggeredAt     time.Time `json:"triggered_at"`
	CooldownMinutes int       `json:"cooldown_minutes"`
}

// WebhookResult 表示一次 Webhook 推送的执行结果。
type WebhookResult struct {
	Delivered  bool   `json:"delivered"`
	StatusCode int    `json:"status_code"`
	Error      string `json:"error,omitempty"`
}

// ValidateWebhookURL 校验 Webhook 地址必须为合法的 http/https URL 且包含非空主机名，
// 同时禁止控制字符与超长地址（兼容测试中的 httptest.Server 本地地址）。
func ValidateWebhookURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("Webhook URL 不能为空")
	}
	if utf8.RuneCountInString(trimmed) > MaxWebhookURLRunes {
		return "", fmt.Errorf("Webhook URL 长度不能超过 %d 个字符", MaxWebhookURLRunes)
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", fmt.Errorf("Webhook URL 不能包含空白或控制字符")
		}
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("Webhook URL 格式无效")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("Webhook URL 仅支持 http 或 https 协议")
	}
	if strings.TrimSpace(parsed.Host) == "" || strings.TrimSpace(parsed.Hostname()) == "" {
		return "", fmt.Errorf("Webhook URL 必须包含有效的主机名")
	}
	return trimmed, nil
}

// MaskWebhookURL 对 Webhook URL 中的敏感部分（认证信息、敏感路径令牌段、查询参数值与片段）执行脱敏，
// 供只读角色（viewer）查看规则时避免泄露 Webhook 密钥。
func MaskWebhookURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "***"
	}

	var b strings.Builder
	b.WriteString(strings.ToLower(parsed.Scheme))
	b.WriteString("://")
	if parsed.User != nil {
		b.WriteString("***@")
	}
	b.WriteString(parsed.Host)

	// 路径脱敏：保留最多 1 个简短非密钥前缀段（例如 /webhook、/hooks），隐藏后续令牌段。
	if parsed.Path != "" && parsed.Path != "/" {
		segments := strings.Split(strings.TrimPrefix(parsed.Path, "/"), "/")
		maskedSegs := make([]string, 0, len(segments))
		for i, seg := range segments {
			if seg == "" {
				continue
			}
			if i == 0 && !looksLikeSecretSegment(seg) {
				maskedSegs = append(maskedSegs, seg)
			} else {
				maskedSegs = append(maskedSegs, "***")
				break
			}
		}
		if len(maskedSegs) > 0 {
			b.WriteByte('/')
			b.WriteString(strings.Join(maskedSegs, "/"))
		}
	}

	// 查询参数脱敏：仅保留参数名，所有参数值替换为 ***。
	if parsed.RawQuery != "" {
		pairs := strings.Split(parsed.RawQuery, "&")
		maskedPairs := make([]string, 0, len(pairs))
		for _, pair := range pairs {
			if pair == "" {
				continue
			}
			if idx := strings.IndexByte(pair, '='); idx >= 0 {
				key := pair[:idx]
				maskedPairs = append(maskedPairs, key+"=***")
			} else {
				maskedPairs = append(maskedPairs, "***")
			}
		}
		if len(maskedPairs) > 0 {
			b.WriteByte('?')
			b.WriteString(strings.Join(maskedPairs, "&"))
		}
	}

	return b.String()
}

// WebhookHost 提取 Webhook URL 的安全主机标识（不含路径、查询参数或认证凭据），用于审计日志摘要。
func WebhookHost(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || strings.TrimSpace(parsed.Host) == "" {
		return ""
	}
	return parsed.Host
}

func looksLikeSecretSegment(seg string) bool {
	if len(seg) >= 16 {
		return true
	}
	lower := strings.ToLower(seg)
	return strings.Contains(lower, "token") || strings.Contains(lower, "secret") || strings.Contains(lower, "key")
}
