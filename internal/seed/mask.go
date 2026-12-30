package seed

import (
	"strings"
)

const (
	RedactedValue       = "***REDACTED***"
	RedactedBearerValue = "Bearer ***REDACTED***"
)

// MaskSensitiveMap returns a deep copy of input with sensitive fields masked.
// It masks keys such as Authorization, password, token, phone, cardNo, secret, and cookie.
func MaskSensitiveMap(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	out := make(map[string]any, len(input))
	for k, v := range input {
		out[k] = maskValueForKey(k, v)
	}
	return out
}

func maskValueForKey(key string, val any) any {
	lower := strings.ToLower(strings.TrimSpace(key))

	switch v := val.(type) {
	case map[string]any:
		return MaskSensitiveMap(v)
	case []any:
		copied := make([]any, len(v))
		for i, item := range v {
			copied[i] = maskValueForKey(key, item)
		}
		return copied
	case string:
		return maskStringByKey(lower, v)
	default:
		if isStrictlyRedactedKey(lower) {
			return RedactedValue
		}
		return val
	}
}

func maskStringByKey(lowerKey, value string) string {
	switch {
	case lowerKey == "authorization":
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(value)), "bearer ") {
			return RedactedBearerValue
		}
		return RedactedValue
	case lowerKey == "phone" || lowerKey == "mobile" || lowerKey == "phonenumber" || lowerKey == "phone_number":
		return maskPhone(value)
	case lowerKey == "cardno" || lowerKey == "card_no" || lowerKey == "cardnumber" || lowerKey == "card_number":
		return maskCardNo(value)
	case isStrictlyRedactedKey(lowerKey):
		return RedactedValue
	default:
		return value
	}
}

func isStrictlyRedactedKey(lowerKey string) bool {
	if lowerKey == "" {
		return false
	}
	sensitiveTokens := []string{
		"password",
		"passwd",
		"token",
		"secret",
		"authorization",
		"cookie",
		"apikey",
		"api_key",
		"x-api-key",
	}
	for _, tok := range sensitiveTokens {
		if strings.Contains(lowerKey, tok) {
			return true
		}
	}
	return false
}

func maskPhone(phone string) string {
	digits := strings.TrimSpace(phone)
	if len(digits) < 7 {
		return RedactedValue
	}
	return digits[:3] + "****" + digits[len(digits)-4:]
}

func maskCardNo(card string) string {
	clean := strings.TrimSpace(card)
	if len(clean) < 8 {
		return RedactedValue
	}
	return clean[:4] + "****" + clean[len(clean)-4:]
}
