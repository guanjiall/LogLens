package seed

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode"
)

func TestStreamFieldsConstraints(t *testing.T) {
	want := "deployment.environment.name,service.name,service.instance.id"
	got := strings.Join(StreamFields, ",")
	if got != want {
		t.Fatalf("StreamFields = %q, want %q", got, want)
	}

	forbidden := []string{
		"trace_id",
		"span_id",
		"request_id",
		"user",
		"tenant",
		"ip",
		"url",
		"order_id",
		"app.controller",
		"app.controller_class",
		"app.handler_method",
		"app.handler_signature",
	}
	for _, f := range forbidden {
		for _, sf := range StreamFields {
			if strings.EqualFold(sf, f) {
				t.Errorf("forbidden field %q must NEVER appear in StreamFields", f)
			}
		}
	}

	client := NewClient("http://victorialogs:9428")
	rawURL, err := client.IngestURL()
	if err != nil {
		t.Fatalf("IngestURL() error: %v", err)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("parse IngestURL: %v", err)
	}
	if u.Path != "/insert/jsonline" {
		t.Errorf("path = %q, want /insert/jsonline", u.Path)
	}
	if gotSF := u.Query().Get("_stream_fields"); gotSF != want {
		t.Errorf("_stream_fields = %q, want %q", gotSF, want)
	}
	if gotTF := u.Query().Get("_time_field"); gotTF != TimeField {
		t.Errorf("_time_field = %q, want %q", gotTF, TimeField)
	}
	if gotMF := u.Query().Get("_msg_field"); gotMF != MsgField {
		t.Errorf("_msg_field = %q, want %q", gotMF, MsgField)
	}
}

func TestGenerateCoversAllPR1Requirements(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	entries := Generate(Options{
		Count:      120,
		Hours:      24,
		RandomSeed: 42,
		Now:        now,
	})

	if len(entries) != 120 {
		t.Fatalf("len(entries) = %d, want 120", len(entries))
	}

	services := map[string]bool{}
	envs := map[string]bool{}
	controllers := map[string]bool{}
	controllerClasses := map[string]bool{}
	methods := map[string]bool{}
	levels := map[string]int{}
	traceServices := map[string]map[string]bool{}
	hourBuckets := map[int]bool{}

	removedNonCanonicalFields := []string{
		"app.method",
		"app.method.signature",
		"http.method",
		"http.status_code",
		"level",
	}

	hasChinese := false
	hasEnglish := false
	exceptionCount := 0
	maskedAuthCount := 0
	maskedPasswordCount := 0
	maskedTokenCount := 0
	maskedPhoneCount := 0
	maskedCardCount := 0

	for i, e := range entries {
		// Required stream fields present
		for _, sf := range StreamFields {
			v, ok := e[sf].(string)
			if !ok || strings.TrimSpace(v) == "" {
				t.Fatalf("entry[%d] missing stream field %q", i, sf)
			}
		}

		svc := e["service.name"].(string)
		env := e["deployment.environment.name"].(string)
		services[svc] = true
		envs[env] = true

		// Assert removed non-canonical field names are absent
		for _, legacyField := range removedNonCanonicalFields {
			if _, exists := e[legacyField]; exists {
				t.Fatalf("entry[%d] contains removed non-canonical field %q", i, legacyField)
			}
		}

		// Canonical controller, handler, HTTP, request, and severity fields
		ctrl, _ := e["app.controller"].(string)
		ctrlClass, _ := e["app.controller_class"].(string)
		method, _ := e["app.handler_method"].(string)
		sig, _ := e["app.handler_signature"].(string)
		httpMethod, _ := e["http.request.method"].(string)
		route, _ := e["http.route"].(string)
		reqID, _ := e["request_id"].(string)
		if ctrl == "" || ctrlClass == "" || method == "" || sig == "" || httpMethod == "" || route == "" || reqID == "" {
			t.Fatalf("entry[%d] missing canonical controller/handler/http/request_id fields: %+v", i, e)
		}
		if strings.Contains(ctrl, ".") {
			t.Errorf("entry[%d] app.controller should be short controller name, got %q", i, ctrl)
		}
		if !strings.HasSuffix(ctrlClass, "."+ctrl) {
			t.Errorf("entry[%d] app.controller_class %q should end with .%s", i, ctrlClass, ctrl)
		}
		if statusCode, ok := e["http.response.status_code"].(int); !ok || statusCode <= 0 {
			t.Fatalf("entry[%d] missing valid int http.response.status_code", i)
		}
		if durationMS, ok := e["duration_ms"].(int); !ok || durationMS < 0 {
			t.Fatalf("entry[%d] missing valid int duration_ms", i)
		}
		controllers[ctrl] = true
		controllerClasses[ctrlClass] = true
		methods[method] = true

		// Severity & timestamp
		lvl, _ := e["severity_text"].(string)
		if lvl == "" {
			t.Fatalf("entry[%d] missing severity_text", i)
		}
		levels[lvl]++

		tsStr, _ := e[TimeField].(string)
		ts, err := time.Parse(time.RFC3339Nano, tsStr)
		if err != nil {
			t.Fatalf("entry[%d] invalid _time %q: %v", i, tsStr, err)
		}
		if ts.After(now.Add(time.Minute)) || ts.Before(now.Add(-25*time.Hour)) {
			t.Errorf("entry[%d] timestamp %s outside 24h window ending at %s", i, ts, now)
		}
		hourBuckets[ts.Hour()] = true

		// Bilingual message checks
		msg, _ := e[MsgField].(string)
		if containsHan(msg) {
			hasChinese = true
		}
		if containsASCIIWord(msg) {
			hasEnglish = true
		}

		// Distributed traces
		traceID, _ := e["trace_id"].(string)
		spanID, _ := e["span_id"].(string)
		if traceID == "" || spanID == "" {
			t.Fatalf("entry[%d] missing trace_id or span_id", i)
		}
		if traceServices[traceID] == nil {
			traceServices[traceID] = map[string]bool{}
		}
		traceServices[traceID][svc] = true

		// Exceptions
		if exType, ok := e["exception.type"].(string); ok && exType != "" {
			exceptionCount++
			exMsg, _ := e["exception.message"].(string)
			stack, _ := e["exception.stacktrace"].(string)
			fp, _ := e["code.filepath"].(string)
			ln, _ := e["code.lineno"].(int)
			if exMsg == "" || stack == "" || fp == "" || ln <= 0 {
				t.Errorf("entry[%d] incomplete exception details: type=%q file=%q line=%d", i, exType, fp, ln)
			}
		}

		// HTTP request/response snapshots & sensitive masking
		reqMap, ok := e["http.request"].(map[string]any)
		if !ok {
			t.Fatalf("entry[%d] missing http.request snapshot", i)
		}
		if _, hasDupMethod := reqMap["method"]; hasDupMethod {
			t.Errorf("entry[%d] http.request must not include duplicate 'method' key (conflicts with http.request.method)", i)
		}
		if reqPath, _ := reqMap["path"].(string); reqPath == "" {
			t.Errorf("entry[%d] http.request missing path", i)
		}
		respMap, ok := e["http.response"].(map[string]any)
		if !ok {
			t.Fatalf("entry[%d] missing http.response snapshot", i)
		}
		if _, hasDupStatus := respMap["status_code"]; hasDupStatus {
			t.Errorf("entry[%d] http.response must not include duplicate 'status_code' key (conflicts with http.response.status_code)", i)
		}

		headers, _ := reqMap["headers"].(map[string]any)
		if auth, ok := headers["Authorization"].(string); ok {
			if auth != RedactedBearerValue {
				t.Errorf("entry[%d] unmasked Authorization header: %q", i, auth)
			}
			maskedAuthCount++
		}
		if apiTok, ok := headers["X-Api-Token"].(string); ok && apiTok != RedactedValue {
			t.Errorf("entry[%d] unmasked X-Api-Token header: %q", i, apiTok)
		}

		if body, ok := reqMap["body"].(map[string]any); ok {
			if pw, ok := body["password"].(string); ok {
				if pw != RedactedValue {
					t.Errorf("entry[%d] unmasked password: %q", i, pw)
				}
				maskedPasswordCount++
			}
			if tok, ok := body["token"].(string); ok {
				if tok != RedactedValue {
					t.Errorf("entry[%d] unmasked request token: %q", i, tok)
				}
				maskedTokenCount++
			}
			if phone, ok := body["phone"].(string); ok {
				if !strings.Contains(phone, "****") {
					t.Errorf("entry[%d] unmasked phone: %q", i, phone)
				}
				maskedPhoneCount++
			}
			if card, ok := body["cardNo"].(string); ok {
				if !strings.Contains(card, "****") {
					t.Errorf("entry[%d] unmasked cardNo: %q", i, card)
				}
				maskedCardCount++
			}
		}

		if respBody, ok := respMap["body"].(map[string]any); ok {
			if tok, ok := respBody["token"].(string); ok {
				if tok != RedactedValue {
					t.Errorf("entry[%d] unmasked response token: %q", i, tok)
				}
				maskedTokenCount++
			}
		}

		// Ensure no raw synthetic secret strings leaked anywhere in serialized JSON
		rawJSON, err := json.Marshal(e)
		if err != nil {
			t.Fatalf("marshal entry[%d]: %v", i, err)
		}
		serialized := string(rawJSON)
		for _, leak := range []string{"demo-secret-bearer-", "demo-api-token-", "demo-jwt-token-", "demo-session-token-", "demo-pay-token-", "DemoPass#"} {
			if strings.Contains(serialized, leak) {
				t.Fatalf("entry[%d] leaked unmasked synthetic secret substring %q", i, leak)
			}
		}
	}

	// Assert coverage across all required dimensions
	for _, svc := range []string{"order-service", "payment-service", "inventory-service", "user-service"} {
		if !services[svc] {
			t.Errorf("missing expected service %q", svc)
		}
	}
	for _, env := range []string{"prod", "staging"} {
		if !envs[env] {
			t.Errorf("missing expected environment %q", env)
		}
	}
	if len(controllers) < 4 {
		t.Errorf("expected at least 4 distinct controllers, got %d", len(controllers))
	}
	if len(controllerClasses) < 4 {
		t.Errorf("expected at least 4 distinct controller classes, got %d", len(controllerClasses))
	}
	if len(methods) < 6 {
		t.Errorf("expected at least 6 distinct methods, got %d", len(methods))
	}
	if !hasChinese || !hasEnglish {
		t.Errorf("expected both Chinese (%v) and English (%v) messages", hasChinese, hasEnglish)
	}
	if exceptionCount == 0 {
		t.Errorf("expected exception entries, got 0")
	}
	for _, lvl := range []string{"INFO", "WARN", "ERROR"} {
		if levels[lvl] == 0 {
			t.Errorf("expected non-zero entries for level %q", lvl)
		}
	}
	if len(hourBuckets) < 12 {
		t.Errorf("expected timestamps spread across at least 12 distinct hours, got %d", len(hourBuckets))
	}

	multiServiceTraces := 0
	for _, svcs := range traceServices {
		if len(svcs) >= 3 {
			multiServiceTraces++
		}
	}
	if multiServiceTraces == 0 {
		t.Errorf("expected multi-service correlated traces, got 0")
	}

	if maskedAuthCount == 0 || maskedPasswordCount == 0 || maskedTokenCount == 0 || maskedPhoneCount == 0 || maskedCardCount == 0 {
		t.Errorf("expected masked sensitive fields coverage: auth=%d password=%d token=%d phone=%d card=%d",
			maskedAuthCount, maskedPasswordCount, maskedTokenCount, maskedPhoneCount, maskedCardCount)
	}
}

func TestClientIngestAndWaitReady(t *testing.T) {
	healthCalls := 0
	receivedLines := 0
	var capturedQuery url.Values
	var capturedPath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			healthCalls++
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		case "/insert/jsonline":
			capturedPath = r.URL.Path
			capturedQuery = r.URL.Query()
			scanner := bufio.NewScanner(r.Body)
			for scanner.Scan() {
				line := strings.TrimSpace(scanner.Text())
				if line == "" {
					continue
				}
				var obj map[string]any
				if err := json.Unmarshal([]byte(line), &obj); err != nil {
					t.Errorf("invalid JSON line: %v", err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				receivedLines++
			}
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client := NewClient(srv.URL)
	client.BatchSize = 10

	ctx := context.Background()
	if err := client.WaitReady(ctx, 5*time.Second); err != nil {
		t.Fatalf("WaitReady() error: %v", err)
	}
	if healthCalls == 0 {
		t.Fatalf("expected /health to be called")
	}

	entries := Generate(Options{Count: 25, Hours: 24, RandomSeed: 7})
	sent, err := client.Ingest(ctx, entries)
	if err != nil {
		t.Fatalf("Ingest() error: %v", err)
	}
	if sent != 25 || receivedLines != 25 {
		t.Fatalf("sent=%d receivedLines=%d, want 25", sent, receivedLines)
	}
	if capturedPath != "/insert/jsonline" {
		t.Errorf("capturedPath = %q, want /insert/jsonline", capturedPath)
	}
	if got := capturedQuery.Get("_stream_fields"); got != "deployment.environment.name,service.name,service.instance.id" {
		t.Errorf("_stream_fields = %q", got)
	}
}

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func containsASCIIWord(s string) bool {
	letters := 0
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			letters++
			if letters >= 4 {
				return true
			}
		} else {
			letters = 0
		}
	}
	return false
}
