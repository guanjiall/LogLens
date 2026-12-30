package logsql

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Canonical LogLens / VictoriaLogs schema field names (aligned with PR 1).
const (
	// Low-cardinality stream fields.
	FieldEnv      = "deployment.environment.name"
	FieldService  = "service.name"
	FieldInstance = "service.instance.id"

	// Indexed application, HTTP, trace, severity, and exception fields.
	FieldController          = "app.controller"
	FieldControllerClass     = "app.controller_class"
	FieldMethod              = "app.handler_method"
	FieldSignature           = "app.handler_signature"
	FieldHTTPRoute           = "http.route"
	FieldHTTPMethod          = "http.request.method"
	FieldHTTPStatusCode      = "http.response.status_code"
	FieldRequestID           = "request_id"
	FieldTraceID             = "trace_id"
	FieldSpanID              = "span_id"
	FieldParentSpanID        = "parent_span_id"
	FieldSeverity            = "severity_text"
	FieldDurationMS          = "duration_ms"
	FieldTime                = "_time"
	FieldMsg                 = "_msg"
	FieldExceptionType       = "exception.type"
	FieldExceptionMessage    = "exception.message"
	FieldExceptionStacktrace = "exception.stacktrace"
	FieldCodeFilepath        = "code.filepath"
	FieldCodeLineno          = "code.lineno"
)

const (
	DefaultTimeRange = 24 * time.Hour
	MaxTimeRange     = 30 * 24 * time.Hour

	DefaultLimit = 50
	MaxLimit     = 500
	MaxOffset    = 10000

	maxFieldRunes   = 256
	maxKeywordRunes = 512
)

var allowedLevels = map[string]bool{
	"":      true,
	"ALL":   true,
	"DEBUG": true,
	"INFO":  true,
	"WARN":  true,
	"ERROR": true,
	"FATAL": true,
}

// ValidationError represents an invalid user-supplied search or facet parameter.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string {
	if e.Field == "" {
		return e.Message
	}
	return fmt.Sprintf("invalid %s: %s", e.Field, e.Message)
}

// Filter holds structured, validated search parameters converted into safe LogsQL.
type Filter struct {
	Start      time.Time
	End        time.Time
	Env        string
	Service    string
	Controller string
	Method     string
	Level      string
	Keyword    string
	TraceID    string
	RequestID  string
	Limit      int
	Offset     int
}

// ResolveTimeRange parses optional RFC3339 start/end timestamps, applying safe
// defaults (last 24h) and enforcing start < end and max range <= 30d.
func ResolveTimeRange(startRaw, endRaw string, now time.Time) (time.Time, time.Time, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	startRaw = strings.TrimSpace(startRaw)
	endRaw = strings.TrimSpace(endRaw)

	var (
		start time.Time
		end   time.Time
		err   error
	)

	if startRaw != "" {
		start, err = parseTimestamp(startRaw)
		if err != nil {
			return time.Time{}, time.Time{}, &ValidationError{
				Field:   "start",
				Message: "must be a valid RFC3339 timestamp",
			}
		}
	}

	if endRaw != "" {
		end, err = parseTimestamp(endRaw)
		if err != nil {
			return time.Time{}, time.Time{}, &ValidationError{
				Field:   "end",
				Message: "must be a valid RFC3339 timestamp",
			}
		}
	}

	switch {
	case start.IsZero() && end.IsZero():
		end = now
		start = end.Add(-DefaultTimeRange)
	case start.IsZero():
		start = end.Add(-DefaultTimeRange)
	case end.IsZero():
		end = now
	}

	if !start.Before(end) {
		return time.Time{}, time.Time{}, &ValidationError{
			Field:   "time_range",
			Message: "start must be strictly before end",
		}
	}

	if end.Sub(start) > MaxTimeRange {
		return time.Time{}, time.Time{}, &ValidationError{
			Field:   "time_range",
			Message: fmt.Sprintf("time range must not exceed %d days", int(MaxTimeRange/(24*time.Hour))),
		}
	}

	return start.UTC(), end.UTC(), nil
}

func parseTimestamp(raw string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// NormalizeAndValidate trims, normalizes, clamps, and validates a Filter.
func NormalizeAndValidate(f Filter, now time.Time) (Filter, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}

	// Normalize time range
	if f.Start.IsZero() && f.End.IsZero() {
		f.End = now.UTC()
		f.Start = f.End.Add(-DefaultTimeRange)
	} else if f.Start.IsZero() {
		f.End = f.End.UTC()
		f.Start = f.End.Add(-DefaultTimeRange)
	} else if f.End.IsZero() {
		f.Start = f.Start.UTC()
		f.End = now.UTC()
	} else {
		f.Start = f.Start.UTC()
		f.End = f.End.UTC()
	}

	if !f.Start.Before(f.End) {
		return Filter{}, &ValidationError{
			Field:   "time_range",
			Message: "start must be strictly before end",
		}
	}
	if f.End.Sub(f.Start) > MaxTimeRange {
		return Filter{}, &ValidationError{
			Field:   "time_range",
			Message: fmt.Sprintf("time range must not exceed %d days", int(MaxTimeRange/(24*time.Hour))),
		}
	}

	f.Env = strings.TrimSpace(f.Env)
	f.Service = strings.TrimSpace(f.Service)
	f.Controller = strings.TrimSpace(f.Controller)
	f.Method = strings.TrimSpace(f.Method)
	f.TraceID = strings.TrimSpace(f.TraceID)
	f.RequestID = strings.TrimSpace(f.RequestID)
	f.Keyword = strings.TrimSpace(f.Keyword)
	f.Level = strings.ToUpper(strings.TrimSpace(f.Level))

	if err := validateExactField("env", f.Env); err != nil {
		return Filter{}, err
	}
	if err := validateExactField("service", f.Service); err != nil {
		return Filter{}, err
	}
	if err := validateExactField("controller", f.Controller); err != nil {
		return Filter{}, err
	}
	if err := validateExactField("method", f.Method); err != nil {
		return Filter{}, err
	}
	if err := validateExactField("trace_id", f.TraceID); err != nil {
		return Filter{}, err
	}
	if err := validateExactField("request_id", f.RequestID); err != nil {
		return Filter{}, err
	}

	if !allowedLevels[f.Level] {
		return Filter{}, &ValidationError{
			Field:   "level",
			Message: fmt.Sprintf("unsupported severity level %q (allowed: DEBUG, INFO, WARN, ERROR, FATAL, ALL)", f.Level),
		}
	}
	if f.Level == "ALL" {
		f.Level = ""
	}

	if err := validateKeyword(f.Keyword); err != nil {
		return Filter{}, err
	}

	if f.Limit < 0 {
		return Filter{}, &ValidationError{
			Field:   "limit",
			Message: "must be >= 0",
		}
	}
	if f.Limit == 0 {
		f.Limit = DefaultLimit
	} else if f.Limit > MaxLimit {
		f.Limit = MaxLimit
	}

	if f.Offset < 0 {
		return Filter{}, &ValidationError{
			Field:   "offset",
			Message: "must be >= 0",
		}
	}
	if f.Offset > MaxOffset {
		return Filter{}, &ValidationError{
			Field:   "offset",
			Message: fmt.Sprintf("must not exceed %d", MaxOffset),
		}
	}

	return f, nil
}

func validateExactField(name, val string) error {
	if val == "" {
		return nil
	}
	if !utf8.ValidString(val) {
		return &ValidationError{Field: name, Message: "must be valid UTF-8"}
	}
	if utf8.RuneCountInString(val) > maxFieldRunes {
		return &ValidationError{
			Field:   name,
			Message: fmt.Sprintf("must not exceed %d characters", maxFieldRunes),
		}
	}
	for _, r := range val {
		if r < 0x20 || r == 0x7f {
			return &ValidationError{
				Field:   name,
				Message: "must not contain control characters or newlines",
			}
		}
	}
	return nil
}

func validateKeyword(val string) error {
	if val == "" {
		return nil
	}
	if !utf8.ValidString(val) {
		return &ValidationError{Field: "keyword", Message: "must be valid UTF-8"}
	}
	if utf8.RuneCountInString(val) > maxKeywordRunes {
		return &ValidationError{
			Field:   "keyword",
			Message: fmt.Sprintf("must not exceed %d characters", maxKeywordRunes),
		}
	}
	for _, r := range val {
		if r == 0x00 || r == 0x7f || (r < 0x20 && r != '\t' && r != '\n' && r != '\r') {
			return &ValidationError{
				Field:   "keyword",
				Message: "must not contain control characters",
			}
		}
	}
	return nil
}

// QuoteString safely encodes an arbitrary string as a LogsQL double-quoted literal.
// All LogsQL meta-characters (quotes, backslashes, pipes, colons, wildcards,
// boolean operators, and whitespace/newlines) are neutralized inside the quoted literal.
func QuoteString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// BuildFilterQuery builds the LogsQL filter expression (without sort/limit/stats pipes).
// Suitable for /select/logsql/field_values and as the base for search/count queries.
func BuildFilterQuery(f Filter) (string, error) {
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}
	return buildFilterExpr(nf), nil
}

// BuildSearchQuery builds a full LogsQL search query sorted newest-first with pagination.
func BuildSearchQuery(f Filter) (string, error) {
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}
	return buildSearchExpr(nf, nf.Limit), nil
}

// BuildSearchQueryWithLimit builds a search query using an explicit fetch limit
// (e.g. limit+1 to detect has_more without an extra query when possible).
func BuildSearchQueryWithLimit(f Filter, fetchLimit int) (string, error) {
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}
	if fetchLimit <= 0 {
		fetchLimit = nf.Limit
	}
	if fetchLimit > MaxLimit+1 {
		fetchLimit = MaxLimit + 1
	}
	return buildSearchExpr(nf, fetchLimit), nil
}

// BuildCountQuery builds a LogsQL stats query returning total matching log count.
func BuildCountQuery(f Filter) (string, error) {
	nf, err := NormalizeAndValidate(f, time.Now().UTC())
	if err != nil {
		return "", err
	}
	return buildFilterExpr(nf) + " | stats count() as total", nil
}

func buildFilterExpr(f Filter) string {
	parts := make([]string, 0, 9)

	parts = append(parts, fmt.Sprintf("%s:[%s, %s]",
		FieldTime,
		f.Start.UTC().Format(time.RFC3339Nano),
		f.End.UTC().Format(time.RFC3339Nano),
	))

	if f.Env != "" {
		parts = append(parts, FieldEnv+":="+QuoteString(f.Env))
	}
	if f.Service != "" {
		parts = append(parts, FieldService+":="+QuoteString(f.Service))
	}
	if f.Controller != "" {
		parts = append(parts, FieldController+":="+QuoteString(f.Controller))
	}
	if f.Method != "" {
		parts = append(parts, FieldMethod+":="+QuoteString(f.Method))
	}
	if f.Level != "" {
		parts = append(parts, FieldSeverity+":="+QuoteString(f.Level))
	}
	if f.TraceID != "" {
		parts = append(parts, FieldTraceID+":="+QuoteString(f.TraceID))
	}
	if f.RequestID != "" {
		parts = append(parts, FieldRequestID+":="+QuoteString(f.RequestID))
	}
	if f.Keyword != "" {
		// Quoted phrase filter on _msg safely supports Chinese & English text
		// while preventing pipe or operator injection.
		parts = append(parts, FieldMsg+":"+QuoteString(f.Keyword))
	}

	return strings.Join(parts, " ")
}

func buildSearchExpr(f Filter, limit int) string {
	var b strings.Builder
	b.WriteString(buildFilterExpr(f))
	b.WriteString(" | sort by (_time desc)")
	if f.Offset > 0 {
		b.WriteString(fmt.Sprintf(" | offset %d", f.Offset))
	}
	b.WriteString(fmt.Sprintf(" | limit %d", limit))
	return b.String()
}
