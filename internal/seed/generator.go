package seed

import (
	"fmt"
	"math/rand"
	"time"
)

// StreamFields 定义唯一允许作为 VictoriaLogs 流字段（stream fields）的字段列表。
// 高基数字段（trace_id、span_id、request_id、user、tenant、IP、完整 URL、订单 ID）
// 以及应用层字段（app.controller、app.controller_class、app.handler_method、app.handler_signature）
// 绝对禁止包含在此列表中。
var StreamFields = []string{
	"deployment.environment.name",
	"service.name",
	"service.instance.id",
}

const (
	TimeField = "_time"
	MsgField  = "_msg"
)

// Options 控制合成演示日志的生成参数。
type Options struct {
	Count      int
	Hours      int
	RandomSeed int64
	Now        time.Time
}

// LogEntry 表示单条待写入 VictoriaLogs 的合成 JSON-line 日志记录。
type LogEntry map[string]any

type endpointSpec struct {
	Service         string
	Instances       []string
	Controller      string
	ControllerClass string
	Method          string
	Signature       string
	HTTPMethod      string
	Route           string
}

var catalog = []endpointSpec{
	{
		Service:         "order-service",
		Instances:       []string{"order-service-pod-a1", "order-service-pod-b2"},
		Controller:      "OrderController",
		ControllerClass: "com.demo.order.controller.OrderController",
		Method:          "createOrder",
		Signature:       "OrderController#createOrder(CreateOrderRequest)",
		HTTPMethod:      "POST",
		Route:           "/api/v1/orders",
	},
	{
		Service:         "order-service",
		Instances:       []string{"order-service-pod-a1", "order-service-pod-b2"},
		Controller:      "OrderController",
		ControllerClass: "com.demo.order.controller.OrderController",
		Method:          "cancelOrder",
		Signature:       "OrderController#cancelOrder(String)",
		HTTPMethod:      "POST",
		Route:           "/api/v1/orders/{orderId}/cancel",
	},
	{
		Service:         "payment-service",
		Instances:       []string{"payment-service-pod-a1", "payment-service-pod-b2"},
		Controller:      "PaymentCallbackController",
		ControllerClass: "com.demo.payment.controller.PaymentCallbackController",
		Method:          "handleWebhook",
		Signature:       "PaymentCallbackController#handleWebhook(CallbackPayload)",
		HTTPMethod:      "POST",
		Route:           "/api/v1/payments/callback",
	},
	{
		Service:         "payment-service",
		Instances:       []string{"payment-service-pod-a1", "payment-service-pod-b2"},
		Controller:      "PaymentController",
		ControllerClass: "com.demo.payment.controller.PaymentController",
		Method:          "chargeOrder",
		Signature:       "PaymentController#chargeOrder(ChargeRequest)",
		HTTPMethod:      "POST",
		Route:           "/api/v1/payments/charge",
	},
	{
		Service:         "inventory-service",
		Instances:       []string{"inventory-service-pod-a1", "inventory-service-pod-b2"},
		Controller:      "InventoryController",
		ControllerClass: "com.demo.inventory.controller.InventoryController",
		Method:          "deductStock",
		Signature:       "InventoryController#deductStock(DeductStockRequest)",
		HTTPMethod:      "POST",
		Route:           "/api/v1/inventory/deduct",
	},
	{
		Service:         "inventory-service",
		Instances:       []string{"inventory-service-pod-a1", "inventory-service-pod-b2"},
		Controller:      "InventoryController",
		ControllerClass: "com.demo.inventory.controller.InventoryController",
		Method:          "checkAvailability",
		Signature:       "InventoryController#checkAvailability(String)",
		HTTPMethod:      "GET",
		Route:           "/api/v1/inventory/{sku}/availability",
	},
	{
		Service:         "user-service",
		Instances:       []string{"user-service-pod-a1", "user-service-pod-b2"},
		Controller:      "UserAuthController",
		ControllerClass: "com.demo.user.controller.UserAuthController",
		Method:          "login",
		Signature:       "UserAuthController#login(LoginRequest)",
		HTTPMethod:      "POST",
		Route:           "/api/v1/users/login",
	},
	{
		Service:         "user-service",
		Instances:       []string{"user-service-pod-a1", "user-service-pod-b2"},
		Controller:      "UserProfileController",
		ControllerClass: "com.demo.user.controller.UserProfileController",
		Method:          "getProfile",
		Signature:       "UserProfileController#getProfile(String)",
		HTTPMethod:      "GET",
		Route:           "/api/v1/users/{userId}/profile",
	},
}

var environments = []string{"prod", "staging"}

// Generate 生成可复现的 100% 合成演示日志条目，覆盖多个服务、环境、控制器与方法、
// 中英文双语消息、包含文件/行号/堆栈的异常信息、跨服务分布式链路追踪，
// 以及分布在近期小时窗口内的脱敏 HTTP 请求/响应快照。
func Generate(opts Options) []LogEntry {
	if opts.Count <= 0 {
		opts.Count = 300
	}
	if opts.Hours <= 0 {
		opts.Hours = 24
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}

	rng := rand.New(rand.NewSource(opts.RandomSeed))
	entries := make([]LogEntry, 0, opts.Count)

	// 为约 60% 的目标条数生成完整的跨服务分布式链路追踪日志。
	// 每条链路按 user-service -> order-service -> inventory-service -> payment-service 生成 4 条关联日志。
	traceBudget := (opts.Count * 60) / 100
	if traceBudget < 4 && opts.Count >= 4 {
		traceBudget = 4
	}
	numTraces := traceBudget / 4

	for i := 0; i < numTraces && len(entries)+4 <= opts.Count; i++ {
		env := environments[i%len(environments)]
		baseTime := spreadTimestamp(now, opts.Hours, i, maxInt(numTraces, 1), rng)
		traceEntries := buildDistributedTrace(rng, env, baseTime, i)
		entries = append(entries, traceEntries...)
	}

	// 使用分布在整个时间窗口内的独立控制器调用日志补足剩余条数，
	// 覆盖所有服务、环境以及 INFO/WARN/ERROR 日志级别。
	remaining := opts.Count - len(entries)
	for i := 0; i < remaining; i++ {
		env := environments[i%len(environments)]
		spec := catalog[i%len(catalog)]
		ts := spreadTimestamp(now, opts.Hours, i, maxInt(remaining, 1), rng)
		entries = append(entries, buildStandaloneEntry(rng, env, spec, ts, i))
	}

	return entries
}

func buildDistributedTrace(rng *rand.Rand, env string, baseTime time.Time, seq int) []LogEntry {
	traceID := randomHex(rng, 32)
	rootSpanID := randomHex(rng, 16)
	userSpanID := randomHex(rng, 16)
	invSpanID := randomHex(rng, 16)
	paySpanID := randomHex(rng, 16)
	orderID := fmt.Sprintf("ORD-DEMO-%06d", 100000+seq)
	userID := fmt.Sprintf("user-demo-%04d", 1000+(seq%200))
	sku := fmt.Sprintf("SKU-DEMO-%04d", 1000+(seq%50))

	// 轮换场景结果：0=成功(INFO)、1=库存扣减超时(ERROR)、2=支付回调验签异常(ERROR)、3=慢请求告警(WARN)
	scenario := seq % 4

	// 步骤 1：user-service 用户资料/会话校验
	userSpec := catalog[7] // UserProfileController#getProfile
	userEntry := baseEntry(rng, env, userSpec, baseTime, "INFO", traceID, userSpanID, rootSpanID, 200, 12+rng.Intn(25))
	userEntry[MsgField] = fmt.Sprintf("用户会话校验通过: User profile verified for %s", userID)
	userEntry["http.request"] = buildMaskedRequest(fmt.Sprintf("/api/v1/users/%s/profile", userID), map[string]any{
		"userId": userID,
		"phone":  fmt.Sprintf("1380013%04d", 1000+(seq%9000)),
	}, seq)
	userEntry["http.response"] = buildMaskedResponse(map[string]any{
		"code":   "OK",
		"userId": userID,
		"phone":  fmt.Sprintf("1380013%04d", 1000+(seq%9000)),
		"token":  fmt.Sprintf("demo-session-token-%06d", seq),
	})

	// 步骤 2：inventory-service 库存扣减（deductStock）
	invSpec := catalog[4] // InventoryController#deductStock
	invTime := baseTime.Add(35 * time.Millisecond)
	invLevel := "INFO"
	invStatus := 200
	invDuration := 28 + rng.Intn(60)
	invMsg := fmt.Sprintf("库存预占成功: Inventory reserved for %s (qty=1)", sku)
	if scenario == 1 {
		invLevel = "ERROR"
		invStatus = 504
		invDuration = 3015 + rng.Intn(400)
		invMsg = fmt.Sprintf("库存扣减超时: Inventory reservation timed out for %s after %dms", sku, invDuration)
	} else if scenario == 3 {
		invLevel = "WARN"
		invStatus = 200
		invDuration = 680 + rng.Intn(450)
		invMsg = fmt.Sprintf("库存扣减响应较慢: High lock contention detected on %s (%dms)", sku, invDuration)
	}
	invEntry := baseEntry(rng, env, invSpec, invTime, invLevel, traceID, invSpanID, rootSpanID, invStatus, invDuration)
	invEntry[MsgField] = invMsg
	invEntry["http.request"] = buildMaskedRequest(invSpec.Route, map[string]any{
		"orderId": orderID,
		"sku":     sku,
		"qty":     1,
	}, seq)
	invEntry["http.response"] = buildMaskedResponse(map[string]any{
		"code":    statusCodeText(invStatus),
		"sku":     sku,
		"orderId": orderID,
	})
	if scenario == 1 {
		attachException(
			invEntry,
			"com.demo.inventory.exception.StockLockTimeoutException",
			fmt.Sprintf("库存扣减超时: distributed lock wait exceeded 3000ms for %s", sku),
			"InventoryLockManager.java",
			142,
			fmt.Sprintf("com.demo.inventory.exception.StockLockTimeoutException: distributed lock wait exceeded 3000ms for %s\n\tat com.demo.inventory.lock.InventoryLockManager.acquireLock(InventoryLockManager.java:142)\n\tat com.demo.inventory.service.InventoryService.deductStock(InventoryService.java:88)\n\tat com.demo.inventory.controller.InventoryController.deductStock(InventoryController.java:51)", sku),
		)
	}

	// 步骤 3：payment-service 订单支付或回调处理
	paySpec := catalog[3] // PaymentController#chargeOrder
	if scenario == 2 {
		paySpec = catalog[2] // PaymentCallbackController#handleWebhook
	}
	payTime := baseTime.Add(110 * time.Millisecond)
	payLevel := "INFO"
	payStatus := 200
	payDuration := 45 + rng.Intn(85)
	payMsg := fmt.Sprintf("订单支付成功: Payment captured for %s", orderID)
	if scenario == 2 {
		payLevel = "ERROR"
		payStatus = 401
		payDuration = 22 + rng.Intn(30)
		payMsg = fmt.Sprintf("支付回调验签异常: Payment webhook signature verification failed for %s", orderID)
	} else if scenario == 1 {
		payLevel = "WARN"
		payStatus = 409
		payDuration = 18 + rng.Intn(20)
		payMsg = fmt.Sprintf("支付流程已跳过: Skipping charge for %s due to upstream inventory timeout", orderID)
	}
	payEntry := baseEntry(rng, env, paySpec, payTime, payLevel, traceID, paySpanID, rootSpanID, payStatus, payDuration)
	payEntry[MsgField] = payMsg
	payEntry["http.request"] = buildMaskedRequest(paySpec.Route, map[string]any{
		"orderId": orderID,
		"amount":  19900,
		"cardNo":  fmt.Sprintf("622202100112%04d", 1000+(seq%9000)),
		"token":   fmt.Sprintf("demo-pay-token-%06d", seq),
	}, seq)
	payEntry["http.response"] = buildMaskedResponse(map[string]any{
		"code":    statusCodeText(payStatus),
		"orderId": orderID,
		"cardNo":  fmt.Sprintf("622202100112%04d", 1000+(seq%9000)),
	})
	if scenario == 2 {
		attachException(
			payEntry,
			"com.demo.payment.exception.InvalidSignatureException",
			fmt.Sprintf("支付回调验签异常: HMAC-SHA256 digest mismatch for %s", orderID),
			"WebhookSignatureVerifier.java",
			76,
			fmt.Sprintf("com.demo.payment.exception.InvalidSignatureException: HMAC-SHA256 digest mismatch for %s\n\tat com.demo.payment.security.WebhookSignatureVerifier.verify(WebhookSignatureVerifier.java:76)\n\tat com.demo.payment.controller.PaymentCallbackController.handleWebhook(PaymentCallbackController.java:43)", orderID),
		)
	}

	// 步骤 4：order-service 根 Span 完成
	orderSpec := catalog[0] // OrderController#createOrder
	orderTime := baseTime.Add(180 * time.Millisecond)
	orderLevel := "INFO"
	orderStatus := 201
	orderDuration := 140 + rng.Intn(120)
	orderMsg := fmt.Sprintf("订单创建成功: Order %s created and dispatched", orderID)
	if scenario == 1 {
		orderLevel = "ERROR"
		orderStatus = 503
		orderDuration = 3180 + rng.Intn(350)
		orderMsg = fmt.Sprintf("订单创建失败: Order creation failed for %s due to inventory timeout", orderID)
	} else if scenario == 2 {
		orderLevel = "ERROR"
		orderStatus = 500
		orderDuration = 260 + rng.Intn(110)
		orderMsg = fmt.Sprintf("订单创建失败: Order %s payment verification failed", orderID)
	} else if scenario == 3 {
		orderLevel = "WARN"
		orderStatus = 201
		orderDuration = 920 + rng.Intn(500)
		orderMsg = fmt.Sprintf("订单创建耗时偏高: Order %s created with degraded latency (%dms)", orderID, orderDuration)
	}
	orderEntry := baseEntry(rng, env, orderSpec, orderTime, orderLevel, traceID, rootSpanID, "", orderStatus, orderDuration)
	orderEntry[MsgField] = orderMsg
	orderEntry["http.request"] = buildMaskedRequest(orderSpec.Route, map[string]any{
		"orderId": orderID,
		"userId":  userID,
		"sku":     sku,
		"phone":   fmt.Sprintf("1390013%04d", 1000+(seq%9000)),
	}, seq)
	orderEntry["http.response"] = buildMaskedResponse(map[string]any{
		"code":    statusCodeText(orderStatus),
		"orderId": orderID,
	})
	if scenario == 1 || scenario == 2 {
		attachException(
			orderEntry,
			"com.demo.order.exception.OrderCreationException",
			fmt.Sprintf("订单创建失败: unable to finalize order %s", orderID),
			"OrderOrchestrator.java",
			214,
			fmt.Sprintf("com.demo.order.exception.OrderCreationException: unable to finalize order %s\n\tat com.demo.order.service.OrderOrchestrator.createOrder(OrderOrchestrator.java:214)\n\tat com.demo.order.controller.OrderController.createOrder(OrderController.java:64)", orderID),
		)
	}

	return []LogEntry{userEntry, invEntry, payEntry, orderEntry}
}

func buildStandaloneEntry(rng *rand.Rand, env string, spec endpointSpec, ts time.Time, seq int) LogEntry {
	traceID := randomHex(rng, 32)
	spanID := randomHex(rng, 16)

	// 按权重分配日志级别：约 65% INFO、约 20% WARN、约 15% ERROR
	roll := seq % 20
	level := "INFO"
	status := 200
	duration := 15 + rng.Intn(90)
	if roll >= 17 {
		level = "ERROR"
		status = 500
		duration = 420 + rng.Intn(900)
	} else if roll >= 13 {
		level = "WARN"
		status = 429
		duration = 280 + rng.Intn(400)
	}

	entry := baseEntry(rng, env, spec, ts, level, traceID, spanID, "", status, duration)

	switch spec.Method {
	case "login":
		if level == "ERROR" {
			entry[MsgField] = "用户登录鉴权失败: User authentication failed due to invalid credentials"
			entry["http.response.status_code"] = 401
			attachException(
				entry,
				"com.demo.user.exception.AuthenticationFailedException",
				"用户登录鉴权失败: password digest mismatch",
				"UserAuthService.java",
				93,
				"com.demo.user.exception.AuthenticationFailedException: password digest mismatch\n\tat com.demo.user.service.UserAuthService.authenticate(UserAuthService.java:93)\n\tat com.demo.user.controller.UserAuthController.login(UserAuthController.java:39)",
			)
		} else {
			entry[MsgField] = "用户登录成功: Synthetic demo user session issued"
		}
		entry["http.request"] = buildMaskedRequest(spec.Route, map[string]any{
			"username": fmt.Sprintf("demo-user-%03d", seq%100),
			"password": fmt.Sprintf("DemoPass#%04d", seq),
			"phone":    fmt.Sprintf("1370013%04d", 1000+(seq%9000)),
		}, seq)
		entry["http.response"] = buildMaskedResponse(map[string]any{
			"code":  statusCodeText(entry["http.response.status_code"].(int)),
			"token": fmt.Sprintf("demo-jwt-token-%06d", seq),
		})
	case "cancelOrder":
		if level == "ERROR" {
			entry[MsgField] = "订单取消失败: Order cancellation rejected because shipment already started"
			attachException(
				entry,
				"com.demo.order.exception.InvalidOrderStateException",
				"订单取消失败: order already in SHIPPED state",
				"OrderStateMachine.java",
				118,
				"com.demo.order.exception.InvalidOrderStateException: order already in SHIPPED state\n\tat com.demo.order.domain.OrderStateMachine.transition(OrderStateMachine.java:118)\n\tat com.demo.order.controller.OrderController.cancelOrder(OrderController.java:92)",
			)
		} else {
			entry[MsgField] = "订单取消完成: Order cancelled and stock release scheduled"
		}
		entry["http.request"] = buildMaskedRequest(fmt.Sprintf("/api/v1/orders/ORD-DEMO-%06d/cancel", seq), map[string]any{
			"reason": "synthetic_demo_cancel",
		}, seq)
		entry["http.response"] = buildMaskedResponse(map[string]any{
			"code": statusCodeText(status),
		})
	case "checkAvailability":
		if level == "WARN" {
			entry[MsgField] = "库存水位偏低告警: Low stock threshold reached for synthetic SKU"
		} else if level == "ERROR" {
			entry[MsgField] = "库存查询超时: Cache miss and database read timed out"
			attachException(
				entry,
				"com.demo.inventory.exception.InventoryQueryTimeoutException",
				"库存查询超时: read replica query exceeded 1000ms",
				"InventoryRepository.java",
				67,
				"com.demo.inventory.exception.InventoryQueryTimeoutException: read replica query exceeded 1000ms\n\tat com.demo.inventory.repo.InventoryRepository.findBySku(InventoryRepository.java:67)\n\tat com.demo.inventory.controller.InventoryController.checkAvailability(InventoryController.java:34)",
			)
		} else {
			entry[MsgField] = "库存查询成功: Inventory availability fetched from cache"
		}
		entry["http.request"] = buildMaskedRequest(fmt.Sprintf("/api/v1/inventory/SKU-DEMO-%04d/availability", 1000+(seq%50)), map[string]any{}, seq)
		entry["http.response"] = buildMaskedResponse(map[string]any{
			"code":      statusCodeText(status),
			"available": 42,
		})
	default:
		if level == "ERROR" {
			entry[MsgField] = fmt.Sprintf("接口处理异常: Request failed in %s", spec.Signature)
			attachException(
				entry,
				"com.demo.common.exception.ServiceExecutionException",
				fmt.Sprintf("接口处理异常: unexpected downstream failure in %s", spec.Method),
				"ServiceFacade.java",
				154,
				fmt.Sprintf("com.demo.common.exception.ServiceExecutionException: unexpected downstream failure in %s\n\tat com.demo.common.ServiceFacade.execute(ServiceFacade.java:154)\n\tat %s.%s(Controller.java:48)", spec.Method, spec.ControllerClass, spec.Method),
			)
		} else if level == "WARN" {
			entry[MsgField] = fmt.Sprintf("接口触发限流告警: Rate limit approaching on %s", spec.Route)
		} else {
			entry[MsgField] = fmt.Sprintf("请求处理完成: HTTP request completed for %s", spec.Signature)
		}
		entry["http.request"] = buildMaskedRequest(spec.Route, map[string]any{
			"cardNo": fmt.Sprintf("622202100112%04d", 1000+(seq%9000)),
			"phone":  fmt.Sprintf("1360013%04d", 1000+(seq%9000)),
		}, seq)
		entry["http.response"] = buildMaskedResponse(map[string]any{
			"code": statusCodeText(status),
		})
	}

	return entry
}

func baseEntry(
	rng *rand.Rand,
	env string,
	spec endpointSpec,
	ts time.Time,
	level string,
	traceID string,
	spanID string,
	parentSpanID string,
	statusCode int,
	durationMS int,
) LogEntry {
	instanceID := spec.Instances[rng.Intn(len(spec.Instances))]
	entry := LogEntry{
		TimeField:                     ts.UTC().Format(time.RFC3339Nano),
		"severity_text":               level,
		"deployment.environment.name": env,
		"service.name":                spec.Service,
		"service.instance.id":         instanceID,
		"app.controller":              spec.Controller,
		"app.controller_class":        spec.ControllerClass,
		"app.handler_method":          spec.Method,
		"app.handler_signature":       spec.Signature,
		"http.request.method":         spec.HTTPMethod,
		"http.route":                  spec.Route,
		"http.response.status_code":   statusCode,
		"duration_ms":                 durationMS,
		"trace_id":                    traceID,
		"span_id":                     spanID,
		"request_id":                  fmt.Sprintf("req-demo-%s", randomHex(rng, 12)),
	}
	if parentSpanID != "" {
		entry["parent_span_id"] = parentSpanID
	}
	return entry
}

func attachException(entry LogEntry, exType, exMsg, filePath string, lineNo int, stacktrace string) {
	entry["exception.type"] = exType
	entry["exception.message"] = exMsg
	entry["exception.stacktrace"] = stacktrace
	entry["code.filepath"] = filePath
	entry["code.lineno"] = lineNo
}

func buildMaskedRequest(path string, body map[string]any, seq int) map[string]any {
	raw := map[string]any{
		"path": path,
		"headers": map[string]any{
			"Content-Type":  "application/json",
			"Authorization": fmt.Sprintf("Bearer demo-secret-bearer-%06d", seq),
			"X-Api-Token":   fmt.Sprintf("demo-api-token-%06d", seq),
			"X-Request-Src": "loglens-synthetic-demo",
		},
		"body": body,
	}
	return MaskSensitiveMap(raw)
}

func buildMaskedResponse(body map[string]any) map[string]any {
	raw := map[string]any{
		"headers": map[string]any{
			"Content-Type": "application/json",
		},
		"body": body,
	}
	return MaskSensitiveMap(raw)
}

func spreadTimestamp(now time.Time, hours, index, total int, rng *rand.Rand) time.Time {
	window := time.Duration(hours) * time.Hour
	// 在整个时间窗口内均匀分布并加入小幅随机抖动，确保时间直方图各分桶均有数据。
	fraction := float64(index) / float64(maxInt(total, 1))
	offset := time.Duration(fraction * float64(window))
	jitterMax := window / time.Duration(maxInt(total, 1))
	if jitterMax > time.Minute {
		offset += time.Duration(rng.Int63n(int64(jitterMax)))
	}
	if offset > window {
		offset = window - time.Second
	}
	return now.Add(-window + offset).UTC()
}

func randomHex(rng *rand.Rand, length int) string {
	const hexChars = "0123456789abcdef"
	b := make([]byte, length)
	for i := range b {
		b[i] = hexChars[rng.Intn(len(hexChars))]
	}
	return string(b)
}

func statusCodeText(status int) string {
	switch {
	case status >= 200 && status < 300:
		return "OK"
	case status == 401:
		return "UNAUTHORIZED"
	case status == 409:
		return "CONFLICT"
	case status == 429:
		return "RATE_LIMITED"
	case status == 503:
		return "SERVICE_UNAVAILABLE"
	case status == 504:
		return "GATEWAY_TIMEOUT"
	default:
		return "INTERNAL_ERROR"
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
