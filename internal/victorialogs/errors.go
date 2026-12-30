package victorialogs

import (
	"fmt"
	"net/http"
)

// ErrorKind categorizes VictoriaLogs client and upstream failures for HTTP mapping.
type ErrorKind string

const (
	KindUnavailable     ErrorKind = "victorialogs_unavailable"
	KindTimeout         ErrorKind = "query_timeout"
	KindTooManyRequests ErrorKind = "too_many_requests"
	KindInvalidQuery    ErrorKind = "invalid_query"
	KindForbidden       ErrorKind = "forbidden"
)

// Error is a typed error returned by the VictoriaLogs client with deterministic HTTP status mapping.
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

// HTTPStatus maps the typed VictoriaLogs error to the appropriate HTTP response status code.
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
