package server

import (
	"encoding/json"
	"strings"
)

const (
	redactedValue       = "***REDACTED***"
	redactedBearerValue = "Bearer ***REDACTED***"
)

// strictSensitiveKeyTokens 定义需要强制完全脱敏的敏感字段名关键字（不区分大小写）。
var strictSensitiveKeyTokens = []string{
	"password",
	"passwd",
	"token",
	"secret",
	"authorization",
	"cookie",
	"apikey",
	"api_key",
	"api-key",
	"credential",
	"private_key",
	"privatekey",
}

// MaskLogItem 对单条规范化日志执行防御性敏感字段脱敏，确保导出的 JSON 与 CSV
// 均不会泄露 Authorization、Cookie、Set-Cookie、X-Api-Token、password、token、secret、phone、cardNo 等敏感值。
func MaskLogItem(item LogItem) LogItem {
	masked := item

	if item.HTTPRequest != nil {
		reqCopy := &HTTPRequestSnapshot{
			Path: item.HTTPRequest.Path,
		}
		if len(item.HTTPRequest.Headers) > 0 {
			reqCopy.Headers = maskStringMap(item.HTTPRequest.Headers)
		}
		if item.HTTPRequest.Params != nil {
			reqCopy.Params = maskSensitiveAny(item.HTTPRequest.Params, "params")
		}
		if item.HTTPRequest.PathParams != nil {
			reqCopy.PathParams = maskSensitiveAny(item.HTTPRequest.PathParams, "path_params")
		}
		if item.HTTPRequest.Body != nil {
			reqCopy.Body = maskSensitiveAny(item.HTTPRequest.Body, "body")
		}
		masked.HTTPRequest = reqCopy
	}

	if item.HTTPResponse != nil {
		respCopy := &HTTPResponseSnapshot{}
		if len(item.HTTPResponse.Headers) > 0 {
			respCopy.Headers = maskStringMap(item.HTTPResponse.Headers)
		}
		if item.HTTPResponse.Body != nil {
			respCopy.Body = maskSensitiveAny(item.HTTPResponse.Body, "body")
		}
		masked.HTTPResponse = respCopy
	}

	if len(item.Extra) > 0 {
		extraCopy := make(map[string]any, len(item.Extra))
		for k, v := range item.Extra {
			extraCopy[k] = maskSensitiveAny(v, k)
		}
		masked.Extra = extraCopy
	}

	return masked
}

func maskStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = maskStringByKey(k, v)
	}
	return out
}

func maskSensitiveAny(val any, key string) any {
	if val == nil {
		return nil
	}
	switch typed := val.(type) {
	case string:
		// 若字符串本身是嵌套 JSON 对象或数组，优先解析并递归脱敏后回写为脱敏对象/字符串。
		trimmed := strings.TrimSpace(typed)
		if (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) ||
			(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) {
			var parsed any
			dec := json.NewDecoder(strings.NewReader(trimmed))
			dec.UseNumber()
			if err := dec.Decode(&parsed); err == nil {
				maskedNested := maskSensitiveAny(parsed, key)
				if b, err := json.Marshal(maskedNested); err == nil {
					return string(b)
				}
			}
		}
		return maskStringByKey(key, typed)
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = maskSensitiveAny(v, k)
		}
		return out
	case map[string]string:
		return maskStringMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, elem := range typed {
			out[i] = maskSensitiveAny(elem, key)
		}
		return out
	default:
		if isStrictSensitiveKey(key) {
			return redactedValue
		}
		if isPhoneKey(key) {
			return maskPhoneValue(asString(val))
		}
		if isCardNoKey(key) {
			return maskCardNoValue(asString(val))
		}
		return val
	}
}

func isAlreadyMasked(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return false
	}
	if strings.Contains(trimmed, "***") || strings.Contains(trimmed, "****") {
		return true
	}
	upper := strings.ToUpper(trimmed)
	return strings.Contains(upper, "REDACTED") || strings.Contains(upper, "MASKED")
}

// normalizedKeyLeaf 提取点分字段名的末段（例如 "user.cardNo" -> "cardno"），兼容扁平化键名。
func normalizedKeyLeaf(key string) (fullLower, leafLower string) {
	fullLower = strings.ToLower(strings.TrimSpace(key))
	if idx := strings.LastIndex(fullLower, "."); idx >= 0 && idx+1 < len(fullLower) {
		return fullLower, fullLower[idx+1:]
	}
	return fullLower, fullLower
}

func isStrictSensitiveKey(key string) bool {
	fullLower, leafLower := normalizedKeyLeaf(key)
	if fullLower == "" {
		return false
	}
	for _, tok := range strictSensitiveKeyTokens {
		if strings.Contains(leafLower, tok) || strings.Contains(fullLower, tok) {
			return true
		}
	}
	return false
}

func isPhoneKey(key string) bool {
	full, leaf := normalizedKeyLeaf(key)
	switch leaf {
	case "phone", "mobile", "phonenumber", "phone_number", "mobile_phone", "tel":
		return true
	}
	return strings.Contains(leaf, "phone") || strings.Contains(leaf, "mobile") || strings.HasSuffix(full, "_phone") || strings.HasSuffix(full, "_mobile")
}

func isCardNoKey(key string) bool {
	full, leaf := normalizedKeyLeaf(key)
	switch leaf {
	case "cardno", "card_no", "cardnumber", "card_number", "bankcard", "bank_card", "idcard", "id_card":
		return true
	}
	return strings.Contains(leaf, "cardno") ||
		strings.Contains(leaf, "card_no") ||
		strings.Contains(leaf, "cardnumber") ||
		strings.Contains(leaf, "card_number") ||
		strings.Contains(leaf, "bankcard") ||
		strings.Contains(leaf, "bank_card") ||
		strings.Contains(full, "id_card") ||
		strings.Contains(full, "idcard")
}

func maskPhoneValue(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || isAlreadyMasked(trimmed) {
		return value
	}
	runes := []rune(trimmed)
	if len(runes) < 7 {
		return redactedValue
	}
	return string(runes[:3]) + "****" + string(runes[len(runes)-4:])
}

func maskCardNoValue(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || isAlreadyMasked(trimmed) {
		return value
	}
	runes := []rune(trimmed)
	if len(runes) < 8 {
		return redactedValue
	}
	return string(runes[:4]) + "****" + string(runes[len(runes)-4:])
}

func maskStringByKey(key, value string) string {
	fullLower, leafLower := normalizedKeyLeaf(key)
	if fullLower == "" || strings.TrimSpace(value) == "" {
		return value
	}

	if leafLower == "authorization" || strings.HasSuffix(fullLower, ".authorization") {
		if isAlreadyMasked(value) {
			return value
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(value)), "bearer ") {
			return redactedBearerValue
		}
		return redactedValue
	}

	if isPhoneKey(key) {
		return maskPhoneValue(value)
	}
	if isCardNoKey(key) {
		return maskCardNoValue(value)
	}
	if isStrictSensitiveKey(key) {
		if isAlreadyMasked(value) {
			return value
		}
		return redactedValue
	}
	return value
}
