package server

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/guanjiall/LogLens/internal/logsql"
)

// HTTPRequestSnapshot holds reconstructed HTTP request details from flattened VictoriaLogs fields.
type HTTPRequestSnapshot struct {
	Path    string            `json:"path,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    any               `json:"body,omitempty"`
}

// HTTPResponseSnapshot holds reconstructed HTTP response details from flattened VictoriaLogs fields.
type HTTPResponseSnapshot struct {
	Headers map[string]string `json:"headers,omitempty"`
	Body    any               `json:"body,omitempty"`
}

// LogItem is the normalized JSON representation of a single log entry returned by POST /api/search.
// It preserves all canonical LogLens schema fields and reconstructs nested http.request/http.response objects.
type LogItem struct {
	Time                string                `json:"_time"`
	Message             string                `json:"_msg"`
	SeverityText        string                `json:"severity_text,omitempty"`
	Environment         string                `json:"deployment.environment.name,omitempty"`
	ServiceName         string                `json:"service.name,omitempty"`
	InstanceID          string                `json:"service.instance.id,omitempty"`
	Controller          string                `json:"app.controller,omitempty"`
	ControllerClass     string                `json:"app.controller_class,omitempty"`
	HandlerMethod       string                `json:"app.handler_method,omitempty"`
	HandlerSignature    string                `json:"app.handler_signature,omitempty"`
	HTTPRoute           string                `json:"http.route,omitempty"`
	HTTPMethod          string                `json:"http.request.method,omitempty"`
	HTTPStatusCode      *int                  `json:"http.response.status_code,omitempty"`
	DurationMS          *int64                `json:"duration_ms,omitempty"`
	RequestID           string                `json:"request_id,omitempty"`
	TraceID             string                `json:"trace_id,omitempty"`
	SpanID              string                `json:"span_id,omitempty"`
	ParentSpanID        string                `json:"parent_span_id,omitempty"`
	ExceptionType       string                `json:"exception.type,omitempty"`
	ExceptionMessage    string                `json:"exception.message,omitempty"`
	ExceptionStacktrace string                `json:"exception.stacktrace,omitempty"`
	CodeFilepath        string                `json:"code.filepath,omitempty"`
	CodeLineno          *int                  `json:"code.lineno,omitempty"`
	HTTPRequest         *HTTPRequestSnapshot  `json:"http.request,omitempty"`
	HTTPResponse        *HTTPResponseSnapshot `json:"http.response,omitempty"`
	Extra               map[string]any        `json:"extra,omitempty"`
}

var canonicalKeys = map[string]bool{
	logsql.FieldTime:                true,
	logsql.FieldMsg:                 true,
	logsql.FieldSeverity:            true,
	logsql.FieldEnv:                 true,
	logsql.FieldService:             true,
	logsql.FieldInstance:            true,
	logsql.FieldController:          true,
	logsql.FieldControllerClass:     true,
	logsql.FieldMethod:              true,
	logsql.FieldSignature:           true,
	logsql.FieldHTTPRoute:           true,
	logsql.FieldHTTPMethod:          true,
	logsql.FieldHTTPStatusCode:      true,
	logsql.FieldDurationMS:          true,
	logsql.FieldRequestID:           true,
	logsql.FieldTraceID:             true,
	logsql.FieldSpanID:              true,
	logsql.FieldParentSpanID:        true,
	logsql.FieldExceptionType:       true,
	logsql.FieldExceptionMessage:    true,
	logsql.FieldExceptionStacktrace: true,
	logsql.FieldCodeFilepath:        true,
	logsql.FieldCodeLineno:          true,
	"_stream":                       true,
	"_stream_id":                    true,
	"http.request":                  true,
	"http.response":                 true,
}

// NormalizeLogRecord converts a raw VictoriaLogs record (which flattens nested JSON fields
// into dot-separated keys and stringifies numbers) into a structured LogItem.
func NormalizeLogRecord(raw map[string]any) LogItem {
	item := LogItem{
		Time:                asString(raw[logsql.FieldTime]),
		Message:             asString(raw[logsql.FieldMsg]),
		SeverityText:        strings.ToUpper(asString(raw[logsql.FieldSeverity])),
		Environment:         asString(raw[logsql.FieldEnv]),
		ServiceName:         asString(raw[logsql.FieldService]),
		InstanceID:          asString(raw[logsql.FieldInstance]),
		Controller:          asString(raw[logsql.FieldController]),
		ControllerClass:     asString(raw[logsql.FieldControllerClass]),
		HandlerMethod:       asString(raw[logsql.FieldMethod]),
		HandlerSignature:    asString(raw[logsql.FieldSignature]),
		HTTPRoute:           asString(raw[logsql.FieldHTTPRoute]),
		HTTPMethod:          asString(raw[logsql.FieldHTTPMethod]),
		HTTPStatusCode:      asIntPtr(raw[logsql.FieldHTTPStatusCode]),
		DurationMS:          asInt64Ptr(raw[logsql.FieldDurationMS]),
		RequestID:           asString(raw[logsql.FieldRequestID]),
		TraceID:             asString(raw[logsql.FieldTraceID]),
		SpanID:              asString(raw[logsql.FieldSpanID]),
		ParentSpanID:        asString(raw[logsql.FieldParentSpanID]),
		ExceptionType:       asString(raw[logsql.FieldExceptionType]),
		ExceptionMessage:    asString(raw[logsql.FieldExceptionMessage]),
		ExceptionStacktrace: asString(raw[logsql.FieldExceptionStacktrace]),
		CodeFilepath:        asString(raw[logsql.FieldCodeFilepath]),
		CodeLineno:          asIntPtr(raw[logsql.FieldCodeLineno]),
	}

	reqSnap := reconstructHTTPRequest(raw)
	if reqSnap != nil {
		item.HTTPRequest = reqSnap
	}

	respSnap := reconstructHTTPResponse(raw)
	if respSnap != nil {
		item.HTTPResponse = respSnap
	}

	var extra map[string]any
	for k, v := range raw {
		if canonicalKeys[k] {
			continue
		}
		if strings.HasPrefix(k, "http.request.") || strings.HasPrefix(k, "http.response.") {
			continue
		}
		if extra == nil {
			extra = make(map[string]any)
		}
		extra[k] = v
	}
	if len(extra) > 0 {
		item.Extra = extra
	}

	return item
}

func reconstructHTTPRequest(raw map[string]any) *HTTPRequestSnapshot {
	snap := &HTTPRequestSnapshot{}
	hasData := false

	// Support already-nested http.request map if returned directly.
	if nested, ok := raw["http.request"].(map[string]any); ok {
		if p := asString(nested["path"]); p != "" {
			snap.Path = p
			hasData = true
		}
		if hdrs, ok := nested["headers"].(map[string]any); ok && len(hdrs) > 0 {
			snap.Headers = make(map[string]string, len(hdrs))
			for k, v := range hdrs {
				snap.Headers[k] = asString(v)
			}
			hasData = true
		}
		if body, ok := nested["body"]; ok && body != nil {
			snap.Body = body
			hasData = true
		}
	}

	// Reconstruct from VictoriaLogs flattened keys:
	// http.request.path, http.request.headers.<name>, http.request.body.<field> or http.request.body.
	// Note: http.request.method is a canonical top-level field and excluded here.
	bodyMap := make(map[string]any)
	for k, v := range raw {
		switch {
		case k == "http.request.path":
			if p := asString(v); p != "" {
				snap.Path = p
				hasData = true
			}
		case strings.HasPrefix(k, "http.request.headers."):
			headerName := strings.TrimPrefix(k, "http.request.headers.")
			if headerName != "" {
				if snap.Headers == nil {
					snap.Headers = make(map[string]string)
				}
				snap.Headers[headerName] = asString(v)
				hasData = true
			}
		case k == "http.request.body":
			snap.Body = decodeMaybeJSON(v)
			hasData = true
		case strings.HasPrefix(k, "http.request.body."):
			subKey := strings.TrimPrefix(k, "http.request.body.")
			if subKey != "" {
				insertNestedKey(bodyMap, subKey, v)
				hasData = true
			}
		}
	}

	if len(bodyMap) > 0 {
		snap.Body = bodyMap
	}
	if !hasData {
		return nil
	}
	return snap
}

func reconstructHTTPResponse(raw map[string]any) *HTTPResponseSnapshot {
	snap := &HTTPResponseSnapshot{}
	hasData := false

	// Support already-nested http.response map if returned directly.
	if nested, ok := raw["http.response"].(map[string]any); ok {
		if hdrs, ok := nested["headers"].(map[string]any); ok && len(hdrs) > 0 {
			snap.Headers = make(map[string]string, len(hdrs))
			for k, v := range hdrs {
				snap.Headers[k] = asString(v)
			}
			hasData = true
		}
		if body, ok := nested["body"]; ok && body != nil {
			snap.Body = body
			hasData = true
		}
	}

	// Reconstruct from VictoriaLogs flattened keys:
	// http.response.headers.<name>, http.response.body.<field> or http.response.body.
	// Note: http.response.status_code is a canonical top-level field and excluded here.
	bodyMap := make(map[string]any)
	for k, v := range raw {
		switch {
		case strings.HasPrefix(k, "http.response.headers."):
			headerName := strings.TrimPrefix(k, "http.response.headers.")
			if headerName != "" {
				if snap.Headers == nil {
					snap.Headers = make(map[string]string)
				}
				snap.Headers[headerName] = asString(v)
				hasData = true
			}
		case k == "http.response.body":
			snap.Body = decodeMaybeJSON(v)
			hasData = true
		case strings.HasPrefix(k, "http.response.body."):
			subKey := strings.TrimPrefix(k, "http.response.body.")
			if subKey != "" {
				insertNestedKey(bodyMap, subKey, v)
				hasData = true
			}
		}
	}

	if len(bodyMap) > 0 {
		snap.Body = bodyMap
	}
	if !hasData {
		return nil
	}
	return snap
}

func insertNestedKey(root map[string]any, dottedKey string, value any) {
	parts := strings.Split(dottedKey, ".")
	curr := root
	for i := 0; i < len(parts)-1; i++ {
		part := parts[i]
		next, ok := curr[part].(map[string]any)
		if !ok {
			next = make(map[string]any)
			curr[part] = next
		}
		curr = next
	}
	curr[parts[len(parts)-1]] = value
}

func decodeMaybeJSON(v any) any {
	s, ok := v.(string)
	if !ok {
		return v
	}
	trimmed := strings.TrimSpace(s)
	if (strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}")) ||
		(strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]")) {
		var parsed any
		if err := json.Unmarshal([]byte(trimmed), &parsed); err == nil {
			return parsed
		}
	}
	return s
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	switch val := v.(type) {
	case string:
		return val
	case json.Number:
		return val.String()
	case float64:
		return strconv.FormatFloat(val, 'f', -1, 64)
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case bool:
		return strconv.FormatBool(val)
	default:
		return ""
	}
}

func asIntPtr(v any) *int {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case int:
		return &val
	case int64:
		i := int(val)
		return &i
	case float64:
		i := int(val)
		return &i
	case json.Number:
		if i, err := val.Int64(); err == nil {
			res := int(i)
			return &res
		}
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return nil
		}
		if i, err := strconv.Atoi(s); err == nil {
			return &i
		}
	}
	return nil
}

func asInt64Ptr(v any) *int64 {
	if v == nil {
		return nil
	}
	switch val := v.(type) {
	case int64:
		return &val
	case int:
		i := int64(val)
		return &i
	case float64:
		i := int64(val)
		return &i
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return &i
		}
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return nil
		}
		if i, err := strconv.ParseInt(s, 10, 64); err == nil {
			return &i
		}
	}
	return nil
}
