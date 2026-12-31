package alert

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// SendWebhook 以 HTTP POST JSON 格式向指定 Webhook 地址推送告警载荷。
// 始终应用超时控制，并在非 2xx 响应时安全截断响应摘要，不泄露原始 Webhook 密钥。
func SendWebhook(ctx context.Context, client *http.Client, webhookURL string, payload WebhookPayload) WebhookResult {
	validURL, err := ValidateWebhookURL(webhookURL)
	if err != nil {
		return WebhookResult{
			Delivered: false,
			Error:     err.Error(),
		}
	}

	if client == nil {
		client = &http.Client{Timeout: DefaultWebhookTimeout}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return WebhookResult{
			Delivered: false,
			Error:     fmt.Sprintf("序列化 Webhook 载荷失败: %v", err),
		}
	}

	reqCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		reqCtx, cancel = context.WithTimeout(ctx, DefaultWebhookTimeout)
		defer cancel()
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, validURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return WebhookResult{
			Delivered: false,
			Error:     "构造 Webhook 请求失败",
		}
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("User-Agent", "LogLens-Alert/1.0")

	resp, err := client.Do(req)
	if err != nil {
		// 仅返回高层网络错误信息，避免 Go net/url.Error 将完整 Webhook URL 暴露到错误消息中。
		return WebhookResult{
			Delivered: false,
			Error:     sanitizeWebhookTransportError(err),
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// 读尽有限响应体以便复用底层 TCP 连接。
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, MaxWebhookErrorSnippetBytes))
		return WebhookResult{
			Delivered:  true,
			StatusCode: resp.StatusCode,
		}
	}

	snippetBytes, _ := io.ReadAll(io.LimitReader(resp.Body, MaxWebhookErrorSnippetBytes))
	snippet := strings.TrimSpace(string(snippetBytes))
	errMsg := fmt.Sprintf("Webhook 返回 HTTP %d", resp.StatusCode)
	if snippet != "" {
		errMsg = fmt.Sprintf("%s: %s", errMsg, snippet)
	}
	return WebhookResult{
		Delivered:  false,
		StatusCode: resp.StatusCode,
		Error:      errMsg,
	}
}

func sanitizeWebhookTransportError(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if strings.Contains(msg, "context deadline exceeded") || strings.Contains(msg, "Client.Timeout") {
		return "Webhook 请求超时"
	}
	if strings.Contains(msg, "context canceled") {
		return "Webhook 请求已取消"
	}
	// 去除可能出现在 net/url.Error 中的完整 URL（含查询参数/令牌）。
	if idx := strings.LastIndex(msg, ": "); idx >= 0 && idx+2 < len(msg) {
		return "Webhook 网络请求失败: " + strings.TrimSpace(msg[idx+2:])
	}
	return "Webhook 网络请求失败"
}
