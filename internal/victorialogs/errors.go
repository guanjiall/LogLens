package victorialogs

import (
	"fmt"
	"net/http"
)

// ErrorKind 对 VictoriaLogs 客户端及上游故障进行分类，用于映射到标准 HTTP 状态码。
type ErrorKind string

const (
	KindUnavailable     ErrorKind = "victorialogs_unavailable"
	KindTimeout         ErrorKind = "query_timeout"
	KindTooManyRequests ErrorKind = "too_many_requests"
	KindInvalidQuery    ErrorKind = "invalid_query"
	KindForbidden       ErrorKind = "forbidden"
)

// Error 是 VictoriaLogs 客户端返回的类型化错误，具有确定性的 HTTP 状态码映射。
type Error struct {
	Kind    ErrorKind
	Message string
	Cause   error
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("%s: %s: %v", e.Kind, e.Message, e.Cause)
	}
	return fmt.Sprintf("%s: %s", e.Kind, e.Message)
}

func (e *Error) Unwrap() error {
	return e.Cause
}

// HTTPStatus 将类型化的 VictoriaLogs 错误映射为对应的 HTTP 响应状态码。
func (e *Error) HTTPStatus() int {
	switch e.Kind {
	case KindUnavailable:
		return http.StatusServiceUnavailable
	case KindTimeout:
		return http.StatusGatewayTimeout
	case KindTooManyRequests:
		return http.StatusTooManyRequests
	case KindInvalidQuery:
		return http.StatusBadRequest
	case KindForbidden:
		return http.StatusForbidden
	default:
		return http.StatusServiceUnavailable
	}
}
