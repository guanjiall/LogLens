# Spring Boot 结构化日志接入指南

本文档面向基于 Spring Boot（2.7.x / 3.x）构建的 Java 微服务，详细说明如何输出完全符合 **LogLens 规范 Schema** 的 JSON Lines 日志，覆盖字段定义、服务与环境标识、控制器/方法自动注入、分布式链路透传、HTTP 请求/响应脱敏快照、`log.info`/`log.error` 约定以及 Logback JSON 编码器配置。

> **安全与合规说明：** 本文档所有服务名（如 `order-service`、`payment-service`）、域名（如 `example.internal`、`demo.local`）、链路 ID 及请求示例均为 100% 合成演示数据，严禁在文档或代码仓库中提交任何真实生产日志、密钥、令牌、个人隐私信息（PII）或内部真实主机名。

---

## 1. 整体接入架构

```text
Spring Boot 应用（JSON Lines 输出到 stdout 或本地滚动日志文件）
   │
   │  每行一条合法 JSON（含 _time、_msg、规范字段与脱敏后的 http.request/http.response）
   ▼
日志采集器（Fluent Bit / Vector，详见 docs/log-file-ingestion.md）
   │
   │  POST http://victorialogs.example.internal:9428/insert/jsonline
   │       ?_stream_fields=deployment.environment.name,service.name,service.instance.id
   │       &_time_field=_time&_msg_field=_msg
   ▼
VictoriaLogs（仅内网访问，严禁公网暴露）
   │
   ▼
LogLens 服务端与前端控制台（统一查询、错误排行与链路排查）
```

---

## 2. 结构化 JSON 日志字段规范

LogLens 的查询过滤、方法错误排行（`POST /api/methods/ranking`）、异常定位与链路回放均依赖以下 **24 个核心规范字段**。接入时请保持字段名与层级结构**完全不变**。

### 2.1 核心规范字段总表

| 字段名 | 类型 | 必填 | 说明与示例 |
| :--- | :--- | :---: | :--- |
| `_time` | string (RFC3339) | 是 | UTC 时间戳，建议精确到毫秒或纳秒，例如 `"2026-05-01T08:12:34.567Z"` |
| `_msg` | string | 是 | 人类可读的日志主消息（支持中英文混合检索），例如 `"订单创建失败: 库存预占超时"` |
| `severity_text` | string | 是 | 大写日志级别：`DEBUG`、`INFO`、`WARN`、`ERROR` |
| `service.name` | string | 是 | 逻辑服务名（低基数，属于流字段），例如 `"order-service"` |
| `deployment.environment.name` | string | 是 | 部署环境标识（低基数，属于流字段），例如 `"prod"`、`"staging"`、`"dev"` |
| `service.instance.id` | string | 是 | 实例或 Pod 标识（低基数，属于流字段），例如 `"order-service-pod-a1"` |
| `trace_id` | string | 推荐 | 分布式追踪链路 ID（32 位小写十六进制），例如 `"4bf92f3577b34da6a3ce929d0e0e4736"` |
| `span_id` | string | 推荐 | 当前调用跨度 ID（16 位小写十六进制），例如 `"00f067aa0ba902b7"` |
| `request_id` | string | 推荐 | 单次 HTTP 请求唯一标识（如网关透传或回退生成的 UUID），例如 `"req-demo-9f31a2"` |
| `app.controller` | string | 推荐 | Spring MVC 控制器短类名，例如 `"OrderController"` |
| `app.controller_class` | string | 推荐 | 控制器全限定类名（FQCN），例如 `"com.demo.order.controller.OrderController"` |
| `app.handler_method` | string | 推荐 | 处理该请求的控制器方法名，例如 `"createOrder"` |
| `app.handler_signature` | string | 推荐 | 控制器与方法签名，例如 `"OrderController#createOrder(CreateOrderRequest)"` |
| `http.route` | string | 推荐 | 路由模板（**禁止填入带动态 ID 的原始路径**），例如 `"/api/v1/orders/{orderId}/cancel"` |
| `http.request.method` | string | 推荐 | 顶层 HTTP 请求方法，例如 `"POST"`、`"GET"` |
| `http.response.status_code` | integer | 推荐 | 顶层 HTTP 响应状态码，例如 `200`、`400`、`504` |
| `duration_ms` | integer | 推荐 | 请求处理耗时（毫秒），例如 `128` |
| `exception.type` | string | 异常时 | 异常类的全限定名，例如 `"com.demo.inventory.exception.StockLockTimeoutException"` |
| `exception.message` | string | 异常时 | 异常消息文本，例如 `"库存扣减超时: distributed lock wait exceeded 3000ms"` |
| `exception.stacktrace` | string | 异常时 | 完整异常堆栈字符串（保留换行符 `\n`） |
| `code.filepath` | string | 异常时 | 抛出异常或打印日志的源文件名，例如 `"InventoryLockManager.java"` |
| `code.lineno` | integer | 异常时 | 对应源代码行号，例如 `142` |
| `log.logger` | string | 是 | Logger 名称，例如 `"com.demo.order.service.OrderService"` |
| `thread.name` | string | 是 | 执行当前日志语句的线程名，例如 `"http-nio-8080-exec-12"` |

> **可选扩展字段：** 如需展示跨服务父子调用层级，可额外附加 `parent_span_id`；如需在 LogLens 右侧详情抽屉的“请求/响应”标签页展示完整入参与出参，请按第 6 节格式附加 `http.request` 与 `http.response` 对象。

### 2.2 重要避坑：防止 VictoriaLogs 字段扁平化冲突

VictoriaLogs 在写入嵌套 JSON 时，会自动使用点号 `.` 将嵌套对象展平为扁平字段。例如，若同时在顶层写入 `http.request.method` 和在嵌套对象 `http.request` 内写入 `method`，展平后两者都会变成键 `http.request.method`，导致字段值互相覆盖或解析异常！

- **正确做法：**
  - `http.request.method` 与 `http.response.status_code` **仅作为顶层规范字段输出**。
  - 嵌套对象 `http.request` 内**只放** `path`、`headers`、`params`、`path_params`、`body`、`body_size`、`body_truncated`，**不要**再放 `method`。
  - 嵌套对象 `http.response` 内**只放** `headers`、`body`、`body_size`、`body_truncated`，**不要**再放 `status_code`。

```json
{
  "_time": "2026-05-01T08:12:34.567Z",
  "_msg": "订单创建成功: Order ORD-DEMO-100042 created",
  "severity_text": "INFO",
  "service.name": "order-service",
  "deployment.environment.name": "prod",
  "service.instance.id": "order-service-pod-a1",
  "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
  "span_id": "00f067aa0ba902b7",
  "request_id": "req-demo-100042",
  "app.controller": "OrderController",
  "app.controller_class": "com.demo.order.controller.OrderController",
  "app.handler_method": "createOrder",
  "app.handler_signature": "OrderController#createOrder(CreateOrderRequest)",
  "http.route": "/api/v1/orders",
  "http.request.method": "POST",
  "http.response.status_code": 200,
  "duration_ms": 84,
  "log.logger": "com.demo.order.web.HttpAccessLogFilter",
  "thread.name": "http-nio-8080-exec-12",
  "http.request": {
    "path": "/api/v1/orders",
    "headers": {
      "Content-Type": "application/json",
      "Authorization": "Bearer ***REDACTED***",
      "X-Request-Id": "req-demo-100042"
    },
    "params": {
      "source": "web"
    },
    "path_params": {},
    "body": {
      "sku": "SKU-DEMO-1001",
      "qty": 1,
      "phone": "138****8001"
    },
    "body_size": 68,
    "body_truncated": false
  },
  "http.response": {
    "headers": {
      "Content-Type": "application/json"
    },
    "body": {
      "code": "OK",
      "orderId": "ORD-DEMO-100042"
    },
    "body_size": 41,
    "body_truncated": false
  }
}
```

---

## 3. `service.name` 过滤与环境/实例标识注入

LogLens 在 VictoriaLogs 中严格以以下三个低基数字段作为日志流键（`_stream_fields`）：

```text
_stream_fields=deployment.environment.name,service.name,service.instance.id
```

因此，每个 Spring Boot 服务必须在启动配置中提供稳定的服务名、环境名与实例 ID，确保在 LogLens 控制台的 **环境（Env）** 与 **服务（Service）** 下拉筛选中能精确命中。

### 3.1 `application.yml` 配置示例

```yaml
# 应用基础标识配置（供 Logback 与拦截器统一读取）
spring:
  application:
    # 对应规范字段 service.name，建议使用小写短横线命名
    name: ${SERVICE_NAME:order-service}

loglens:
  logging:
    # 对应规范字段 deployment.environment.name（如 prod / staging / dev）
    environment: ${DEPLOYMENT_ENV:staging}
    # 对应规范字段 service.instance.id（优先取 K8s Pod 名称，回退到主机名）
    instance-id: ${POD_NAME:${HOSTNAME:order-service-local-1}}
    # 请求与响应体快照最大字节数（超过后截断并标记 body_truncated=true）
    max-body-bytes: 16384
```

### 3.2 Kubernetes 环境变量注入示例

```yaml
# 在 Deployment 的容器 env 中注入规范流字段所需的环境变量
env:
  - name: SERVICE_NAME
    value: "order-service"
  - name: DEPLOYMENT_ENV
    value: "prod"
  - name: POD_NAME
    valueFrom:
      fieldRef:
        # 使用 Downward API 注入 Pod 名称作为 service.instance.id
        fieldPath: metadata.name
```

---

## 4. `HandlerInterceptor` 自动注入控制器与路由信息

为使业务代码无需手动传递类名和方法名，同时支撑 LogLens 的 **方法错误排行（`POST /api/methods/ranking`）**，推荐使用 Spring MVC `HandlerInterceptor` 自动提取控制器元信息与路由模板，并在 `afterCompletion` 中彻底清理 MDC，防止 Tomcat 线程池复用导致上下文串味。

```java
package com.demo.common.logging;

import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import org.slf4j.MDC;
import org.springframework.stereotype.Component;
import org.springframework.web.method.HandlerMethod;
import org.springframework.web.servlet.HandlerInterceptor;
import org.springframework.web.servlet.HandlerMapping;

import java.lang.reflect.Method;
import java.util.Arrays;
import java.util.stream.Collectors;

/**
 * Spring MVC 拦截器：自动向 MDC 与请求属性注入控制器、方法签名及路由模板。
 */
@Component
public class LogLensHandlerInterceptor implements HandlerInterceptor {

    // 与 LogLens 规范 Schema 一致的 MDC 键名常量
    public static final String MDC_CONTROLLER = "app.controller";
    public static final String MDC_CONTROLLER_CLASS = "app.controller_class";
    public static final String MDC_HANDLER_METHOD = "app.handler_method";
    public static final String MDC_HANDLER_SIGNATURE = "app.handler_signature";
    public static final String MDC_HTTP_ROUTE = "http.route";

    // 保存在 HttpServletRequest 中的属性键，便于外层 Filter 在请求结束后读取
    public static final String ATTR_HANDLER_META_PREFIX = "loglens.meta.";

    @Override
    public boolean preHandle(HttpServletRequest request, HttpServletResponse response, Object handler) {
        if (handler instanceof HandlerMethod handlerMethod) {
            Class<?> beanType = handlerMethod.getBeanType();
            Method method = handlerMethod.getMethod();

            // 提取短类名、全限定类名（FQCN）、方法名与可读方法签名
            String controller = beanType.getSimpleName();
            String controllerClass = beanType.getName();
            String methodName = method.getName();
            String paramTypes = Arrays.stream(method.getParameterTypes())
                    .map(Class::getSimpleName)
                    .collect(Collectors.joining(", "));
            String signature = controller + "#" + methodName + "(" + paramTypes + ")";

            putMeta(request, MDC_CONTROLLER, controller);
            putMeta(request, MDC_CONTROLLER_CLASS, controllerClass);
            putMeta(request, MDC_HANDLER_METHOD, methodName);
            putMeta(request, MDC_HANDLER_SIGNATURE, signature);
        }

        // 从 Spring MVC 获取最佳匹配路由模板（如 /api/v1/orders/{orderId}/cancel）
        Object bestPattern = request.getAttribute(HandlerMapping.BEST_MATCHING_PATTERN_ATTRIBUTE);
        if (bestPattern != null) {
            putMeta(request, MDC_HTTP_ROUTE, bestPattern.toString());
        }
        return true;
    }

    @Override
    public void afterCompletion(
            HttpServletRequest request,
            HttpServletResponse response,
            Object handler,
            Exception ex
    ) {
        // 必须在请求结束时清理 MDC，避免线程池复用导致下一请求继承脏数据
        MDC.remove(MDC_CONTROLLER);
        MDC.remove(MDC_CONTROLLER_CLASS);
        MDC.remove(MDC_HANDLER_METHOD);
        MDC.remove(MDC_HANDLER_SIGNATURE);
        MDC.remove(MDC_HTTP_ROUTE);
    }

    private void putMeta(HttpServletRequest request, String key, String value) {
        if (value == null || value.isEmpty()) {
            return;
        }
        MDC.put(key, value);
        request.setAttribute(ATTR_HANDLER_META_PREFIX + key, value);
    }
}
```

### 注册拦截器

```java
package com.demo.common.logging;

import org.springframework.context.annotation.Configuration;
import org.springframework.web.servlet.config.annotation.InterceptorRegistry;
import org.springframework.web.servlet.config.annotation.WebMvcConfigurer;

/**
 * 将 LogLensHandlerInterceptor 注册到所有业务 API 路径。
 */
@Configuration
public class LogLensWebMvcConfig implements WebMvcConfigurer {

    private final LogLensHandlerInterceptor interceptor;

    public LogLensWebMvcConfig(LogLensHandlerInterceptor interceptor) {
        this.interceptor = interceptor;
    }

    @Override
    public void addInterceptors(InterceptorRegistry registry) {
        // 排除健康检查与静态资源，避免产生无意义的高频探测噪声
        registry.addInterceptor(interceptor)
                .addPathPatterns("/api/**")
                .excludePathPatterns("/actuator/health", "/healthz");
    }
}
```

---

## 5. `trace_id` / `span_id` / `request_id` 链路透传与 MDC 管理

为在 LogLens 详情抽屉的 **链路日志** 标签页中串联跨服务完整时间线，每条日志都应携带一致的 `trace_id`、`span_id` 与 `request_id`。

### 5.1 推荐方案：W3C `traceparent` + Micrometer Tracing / OpenTelemetry

在 Spring Boot 3.x 中引入 `micrometer-tracing-bridge-otel`（或 OpenTelemetry Java Agent）后，框架会自动解析上游 W3C `traceparent` 请求头（格式：`00-<32位trace_id>-<16位span_id>-01`）并自动写入 MDC 键 `traceId` / `spanId`。在 Logback 中将其映射为规范字段 `trace_id` 与 `span_id` 即可。

### 5.2 回退生成与 `request_id` 透传过滤器

若部分遗留服务或外部调用方未携带 `traceparent` 或 `X-Request-Id`，应在最外层 `OncePerRequestFilter` 中执行回退生成并写入响应头，确保所有日志均有可追踪 ID：

```java
package com.demo.common.logging;

import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import org.slf4j.MDC;
import org.springframework.core.Ordered;
import org.springframework.core.annotation.Order;
import org.springframework.stereotype.Component;
import org.springframework.web.filter.OncePerRequestFilter;

import java.io.IOException;
import java.security.SecureRandom;
import java.util.HexFormat;
import java.util.UUID;

/**
 * 链路追踪与请求 ID 过滤器：优先复用 W3C traceparent / Micrometer 上下文，
 * 缺失时自动回退生成规范格式的 trace_id、span_id 与 request_id。
 */
@Component
@Order(Ordered.HIGHEST_PRECEDENCE)
public class TraceContextFilter extends OncePerRequestFilter {

    public static final String HEADER_TRACEPARENT = "traceparent";
    public static final String HEADER_REQUEST_ID = "X-Request-Id";

    private static final SecureRandom RANDOM = new SecureRandom();
    private static final HexFormat HEX = HexFormat.of();

    @Override
    protected void doFilterInternal(
            HttpServletRequest request,
            HttpServletResponse response,
            FilterChain filterChain
    ) throws ServletException, IOException {
        // 1. 优先复用 Micrometer/OTel 已注入的 traceId，否则解析 traceparent 或回退生成 32 位十六进制
        String traceId = firstNonBlank(
                MDC.get("trace_id"),
                MDC.get("traceId"),
                extractTraceIdFromTraceparent(request.getHeader(HEADER_TRACEPARENT)),
                randomHex(16)
        );
        // 2. 优先复用当前 spanId，否则回退生成 16 位十六进制
        String spanId = firstNonBlank(
                MDC.get("span_id"),
                MDC.get("spanId"),
                randomHex(8)
        );
        // 3. 优先透传上游 X-Request-Id，否则生成唯一请求标识
        String requestId = firstNonBlank(
                request.getHeader(HEADER_REQUEST_ID),
                "req-" + UUID.randomUUID().toString().replace("-", "").substring(0, 12)
        );

        MDC.put("trace_id", traceId);
        MDC.put("span_id", spanId);
        MDC.put("request_id", requestId);

        // 回写响应头，便于前端或上游网关快速定位请求
        response.setHeader(HEADER_REQUEST_ID, requestId);

        try {
            filterChain.doFilter(request, response);
        } finally {
            // 请求结束强制清理，避免线程复用污染
            MDC.remove("trace_id");
            MDC.remove("span_id");
            MDC.remove("request_id");
        }
    }

    private String extractTraceIdFromTraceparent(String header) {
        if (header == null || header.isBlank()) {
            return null;
        }
        // W3C traceparent 格式：version-traceId-parentId-traceFlags
        String[] parts = header.trim().split("-");
        if (parts.length >= 4 && parts[1].length() == 32) {
            return parts[1].toLowerCase();
        }
        return null;
    }

    private String randomHex(int byteLen) {
        byte[] bytes = new byte[byteLen];
        RANDOM.nextBytes(bytes);
        return HEX.formatHex(bytes);
    }

    private String firstNonBlank(String... values) {
        for (String v : values) {
            if (v != null && !v.isBlank()) {
                return v.trim();
            }
        }
        return "";
    }
}
```

### 5.3 下游调用与异步线程池透传

- **HTTP 客户端（`RestClient` / `RestTemplate` / `OpenFeign`）：** 注册客户端拦截器，将当前 MDC 中的 `trace_id`（封装为 W3C `traceparent`）与 `request_id`（写入 `X-Request-Id`）自动附加到下游请求头。
- **异步线程池（`@Async` / `ThreadPoolTaskExecutor`）：** 配置 `TaskDecorator`，在提交任务时复制父线程 `MDC.getCopyOfContextMap()`，在子线程执行前后恢复并在 `finally` 中调用 `MDC.clear()`。

```java
// 异步线程池 MDC 透传装饰器示例
public class MdcTaskDecorator implements org.springframework.core.task.TaskDecorator {
    @Override
    public Runnable decorate(Runnable runnable) {
        // 在主线程捕获当前 MDC 上下文快照
        java.util.Map<String, String> contextMap = MDC.getCopyOfContextMap();
        return () -> {
            try {
                if (contextMap != null) {
                    MDC.setContextMap(contextMap);
                }
                runnable.run();
            } finally {
                // 子线程执行完毕后必须清空 MDC
                MDC.clear();
            }
        };
    }
}
```

---

## 6. 完整 `http.request` / `http.response` 快照采集规范

LogLens 右侧详情抽屉的 **请求/响应** 标签页会自动还原并高亮展示 `http.request` 与 `http.response` 对象。为保证安全性与性能，采集请求/响应快照必须遵守以下四项核心规则。

### 6.1 明确区分 `params`、`path_params` 与 `body`

| 快照字段 | 语义说明 | Spring MVC 数据来源 | 示例 |
| :--- | :--- | :--- | :--- |
| `http.request.params` | URL 查询参数（Query String）或表单参数（`application/x-www-form-urlencoded`） | `request.getParameterMap()` | `{"page": "1", "size": "20", "status": "PAID"}` |
| `http.request.path_params` | 路由模板中的路径变量（Path Variables） | `request.getAttribute(HandlerMapping.URI_TEMPLATE_VARIABLES_ATTRIBUTE)` | `{"orderId": "ORD-DEMO-100042"}` |
| `http.request.body` | JSON 请求体（解析为结构化对象；非 JSON 文本按字符串保存） | `ContentCachingRequestWrapper.getContentAsByteArray()` | `{"sku": "SKU-DEMO-1001", "qty": 1}` |

> 再次提醒：`http.request` 中**不要**放 `method`，`http.response` 中**不要**放 `status_code`；两者必须保留在顶层 `http.request.method` 和 `http.response.status_code`。

### 6.2 敏感字段脱敏规则

所有请求头、查询参数、请求体与响应体在写入日志前，**必须在应用侧先完成递归脱敏**（LogLens 前端也会做防御性二次脱敏，但绝不能依赖前端替代后端脱敏）：

| 敏感类别 | 匹配键名（大小写不敏感，包含匹配） | 脱敏输出格式 |
| :--- | :--- | :--- |
| 认证凭据 | `Authorization`（Bearer 前缀） | `"Bearer ***REDACTED***"` |
| 通用密钥与令牌 | `password`、`passwd`、`token`、`secret`、`cookie`、`set-cookie`、`api_key`、`apikey`、`x-api-key`、`x-api-token` | `"***REDACTED***"` |
| 手机号 | `phone`、`mobile`、`phoneNumber`、`phone_number` | 保留前 3 位与后 4 位，如 `"138****8001"` |
| 银行卡号 | `cardNo`、`card_no`、`cardNumber`、`card_number` | 保留前 4 位与后 4 位，如 `"6222****8899"` |

### 6.3 请求/响应体大小限制与截断元数据

为避免超大载荷撑爆内存或日志磁盘，必须对 `http.request.body` 和 `http.response.body` 施加字节上限（推荐 **16 KB** 或 **32 KB**），并同步记录元数据字段：

- `body_size`（integer）：原始载荷总字节数。
- `body_truncated`（boolean）：是否发生截断；当 `body_size > maxBodyBytes` 时设为 `true`，并将 `body` 替换为截断后的安全预览字符串（或仅保留截断提示对象）。

### 6.4 必须跳过采集的特殊内容类型

遇到以下场景时，**切勿**缓存或序列化请求/响应体，直接跳过 body 采集（仅记录 `headers` 及 `"<skipped: ...>"` 占位说明）：

1. **文件上传：** `Content-Type` 包含 `multipart/form-data`。
2. **二进制载荷：** `application/octet-stream`、`application/pdf`、`application/zip`、`image/*`、`audio/*`、`video/*`。
3. **文件下载：** 响应头包含 `Content-Disposition: attachment`。
4. **流式推送（SSE）：** `Content-Type` 包含 `text/event-stream`（`ContentCachingResponseWrapper` 会缓冲响应流，导致 SSE 无法实时推送，必须直接放行不包装）。

### 6.5 请求/响应快照采集过滤器参考实现

```java
package com.demo.common.logging;

import com.fasterxml.jackson.databind.ObjectMapper;
import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import net.logstash.logback.argument.StructuredArguments;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Component;
import org.springframework.web.filter.OncePerRequestFilter;
import org.springframework.web.servlet.HandlerMapping;
import org.springframework.web.util.ContentCachingRequestWrapper;
import org.springframework.web.util.ContentCachingResponseWrapper;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Locale;
import java.util.Map;

/**
 * HTTP 访问日志过滤器：采集脱敏后的 http.request / http.response 快照并输出规范访问日志。
 */
@Component
public class HttpAccessLogFilter extends OncePerRequestFilter {

    private static final Logger log = LoggerFactory.getLogger(HttpAccessLogFilter.class);

    private final ObjectMapper objectMapper;
    private final int maxBodyBytes;

    public HttpAccessLogFilter(
            ObjectMapper objectMapper,
            @Value("${loglens.logging.max-body-bytes:16384}") int maxBodyBytes
    ) {
        this.objectMapper = objectMapper;
        this.maxBodyBytes = maxBodyBytes;
    }

    @Override
    protected boolean shouldNotFilter(HttpServletRequest request) {
        // 跳过健康检查与 SSE 流式接口，防止阻塞流式响应
        String uri = request.getRequestURI();
        String accept = request.getHeader("Accept");
        return "/healthz".equals(uri)
                || "/actuator/health".equals(uri)
                || (accept != null && accept.toLowerCase(Locale.ROOT).contains("text/event-stream"));
    }

    @Override
    protected void doFilterInternal(
            HttpServletRequest request,
            HttpServletResponse response,
            FilterChain filterChain
    ) throws ServletException, IOException {
        // 对文件上传与二进制请求跳过 Request Body 缓存
        boolean skipReqBody = isSkippableContentType(request.getContentType());
        ContentCachingRequestWrapper reqWrapper = skipReqBody
                ? null
                : new ContentCachingRequestWrapper(request, maxBodyBytes);
        ContentCachingResponseWrapper respWrapper = new ContentCachingResponseWrapper(response);

        long startNanos = System.nanoTime();
        try {
            filterChain.doFilter(reqWrapper != null ? reqWrapper : request, respWrapper);
        } finally {
            long durationMs = (System.nanoTime() - startNanos) / 1_000_000L;
            emitAccessLog(request, reqWrapper, respWrapper, durationMs);
            // 必须将缓存的响应体写回真实响应流，否则客户端将收到空响应
            respWrapper.copyBodyToResponse();
        }
    }

    private void emitAccessLog(
            HttpServletRequest rawRequest,
            ContentCachingRequestWrapper reqWrapper,
            ContentCachingResponseWrapper respWrapper,
            long durationMs
    ) {
        int status = respWrapper.getStatus();
        Map<String, Object> reqSnapshot = buildRequestSnapshot(rawRequest, reqWrapper);
        Map<String, Object> respSnapshot = buildResponseSnapshot(respWrapper);

        String message = String.format(
                "HTTP 请求完成: %s %s -> %d (%dms)",
                rawRequest.getMethod(), rawRequest.getRequestURI(), status, durationMs
        );

        // 通过 StructuredArguments 将规范字段输出为顶层 JSON 键
        var methodArg = StructuredArguments.kv("http.request.method", rawRequest.getMethod());
        var statusArg = StructuredArguments.kv("http.response.status_code", status);
        var durationArg = StructuredArguments.kv("duration_ms", durationMs);
        var reqArg = StructuredArguments.kv("http.request", reqSnapshot);
        var respArg = StructuredArguments.kv("http.response", respSnapshot);

        if (status >= 500) {
            log.error(message, methodArg, statusArg, durationArg, reqArg, respArg);
        } else if (status >= 400) {
            log.warn(message, methodArg, statusArg, durationArg, reqArg, respArg);
        } else {
            log.info(message, methodArg, statusArg, durationArg, reqArg, respArg);
        }
    }

    @SuppressWarnings("unchecked")
    private Map<String, Object> buildRequestSnapshot(
            HttpServletRequest request,
            ContentCachingRequestWrapper reqWrapper
    ) {
        // 注意：此处严禁放入 method 字段，避免与顶层 http.request.method 冲突
        Map<String, Object> snapshot = new LinkedHashMap<>();
        snapshot.put("path", request.getRequestURI());
        snapshot.put("headers", extractMaskedHeaders(request));
        snapshot.put("params", extractMaskedParams(request));

        Object pathVars = request.getAttribute(HandlerMapping.URI_TEMPLATE_VARIABLES_ATTRIBUTE);
        if (pathVars instanceof Map<?, ?> map && !map.isEmpty()) {
            snapshot.put("path_params", maskMap((Map<String, Object>) map));
        }

        if (reqWrapper == null) {
            snapshot.put("body", "<skipped: binary or multipart>");
            snapshot.put("body_size", Math.max(request.getContentLengthLong(), 0));
            snapshot.put("body_truncated", false);
        } else {
            byte[] content = reqWrapper.getContentAsByteArray();
            populateBodyMetadata(snapshot, content, request.getContentType());
        }
        return snapshot;
    }

    private Map<String, Object> buildResponseSnapshot(ContentCachingResponseWrapper respWrapper) {
        // 注意：此处严禁放入 status_code 字段，避免与顶层 http.response.status_code 冲突
        Map<String, Object> snapshot = new LinkedHashMap<>();
        Map<String, String> headers = new LinkedHashMap<>();
        for (String name : respWrapper.getHeaderNames()) {
            headers.put(name, maskHeaderValue(name, respWrapper.getHeader(name)));
        }
        snapshot.put("headers", headers);

        String contentType = respWrapper.getContentType();
        String disposition = respWrapper.getHeader("Content-Disposition");
        boolean isDownload = disposition != null
                && disposition.toLowerCase(Locale.ROOT).contains("attachment");

        if (isSkippableContentType(contentType) || isDownload) {
            snapshot.put("body", "<skipped: binary, download, or event-stream>");
            snapshot.put("body_size", respWrapper.getContentSize());
            snapshot.put("body_truncated", false);
        } else {
            populateBodyMetadata(snapshot, respWrapper.getContentAsByteArray(), contentType);
        }
        return snapshot;
    }

    private void populateBodyMetadata(Map<String, Object> target, byte[] bytes, String contentType) {
        int size = bytes != null ? bytes.length : 0;
        target.put("body_size", size);
        if (size == 0) {
            target.put("body_truncated", false);
            return;
        }
        if (size > maxBodyBytes) {
            String preview = new String(bytes, 0, maxBodyBytes, StandardCharsets.UTF_8);
            target.put("body", preview + "...<truncated>");
            target.put("body_truncated", true);
            return;
        }
        target.put("body_truncated", false);
        String text = new String(bytes, StandardCharsets.UTF_8);
        if (contentType != null && contentType.toLowerCase(Locale.ROOT).contains("application/json")) {
            try {
                Object parsed = objectMapper.readValue(text, Object.class);
                target.put("body", maskArbitrary(parsed));
                return;
            } catch (Exception ignored) {
                // 非法 JSON 回退为纯文本输出，不中断请求处理
            }
        }
        target.put("body", text);
    }

    private boolean isSkippableContentType(String contentType) {
        if (contentType == null) {
            return false;
        }
        String lower = contentType.toLowerCase(Locale.ROOT);
        return lower.contains("multipart/form-data")
                || lower.contains("application/octet-stream")
                || lower.contains("application/pdf")
                || lower.contains("application/zip")
                || lower.contains("text/event-stream")
                || lower.startsWith("image/")
                || lower.startsWith("audio/")
                || lower.startsWith("video/");
    }

    private Map<String, String> extractMaskedHeaders(HttpServletRequest request) {
        Map<String, String> result = new LinkedHashMap<>();
        for (String name : Collections.list(request.getHeaderNames())) {
            result.put(name, maskHeaderValue(name, request.getHeader(name)));
        }
        return result;
    }

    private Map<String, Object> extractMaskedParams(HttpServletRequest request) {
        Map<String, Object> result = new LinkedHashMap<>();
        request.getParameterMap().forEach((key, values) -> {
            Object raw = (values != null && values.length == 1) ? values[0] : values;
            result.put(key, maskByKey(key, raw));
        });
        return result;
    }

    private String maskHeaderValue(String headerName, String value) {
        if (value == null) {
            return null;
        }
        String lower = headerName.toLowerCase(Locale.ROOT);
        if ("authorization".equals(lower)) {
            return value.toLowerCase(Locale.ROOT).startsWith("bearer ")
                    ? "Bearer ***REDACTED***"
                    : "***REDACTED***";
        }
        if (lower.contains("cookie") || lower.contains("token") || lower.contains("api-key") || lower.contains("secret")) {
            return "***REDACTED***";
        }
        return value;
    }

    @SuppressWarnings("unchecked")
    private Object maskArbitrary(Object node) {
        if (node instanceof Map<?, ?> map) {
            return maskMap((Map<String, Object>) map);
        }
        if (node instanceof Iterable<?> list) {
            var copied = new java.util.ArrayList<>();
            for (Object item : list) {
                copied.add(maskArbitrary(item));
            }
            return copied;
        }
        return node;
    }

    private Map<String, Object> maskMap(Map<String, Object> input) {
        Map<String, Object> out = new LinkedHashMap<>();
        input.forEach((k, v) -> out.put(k, maskByKey(k, v)));
        return out;
    }

    private Object maskByKey(String key, Object value) {
        if (value == null) {
            return null;
        }
        if (value instanceof Map<?, ?> || value instanceof Iterable<?>) {
            return maskArbitrary(value);
        }
        String lower = key.toLowerCase(Locale.ROOT);
        String str = String.valueOf(value);
        if (lower.contains("password") || lower.contains("passwd") || lower.contains("token")
                || lower.contains("secret") || lower.contains("api_key") || lower.contains("apikey")) {
            return "***REDACTED***";
        }
        if ("phone".equals(lower) || "mobile".equals(lower) || "phone_number".equals(lower)) {
            return str.length() >= 7 ? str.substring(0, 3) + "****" + str.substring(str.length() - 4) : "***REDACTED***";
        }
        if ("cardno".equals(lower) || "card_no".equals(lower) || "card_number".equals(lower)) {
            return str.length() >= 8 ? str.substring(0, 4) + "****" + str.substring(str.length() - 4) : "***REDACTED***";
        }
        return value;
    }
}
```

---

## 7. `log.info` / `log.error` 业务日志约定与异常格式化

### 7.1 业务日志编写规范

1. **始终使用参数化占位符 `{}`**，避免字符串拼接，并在必要时结合 `StructuredArguments.kv(...)` 补充可检索结构化字段。
2. **`log.info` 用于关键业务里程碑**（如订单创建、支付回调验签通过、库存预占成功），禁止在循环内高频刷屏。
3. **`log.warn` 用于可恢复异常或慢操作告警**（如触发降级、耗时超过阈值、业务参数校验不通过）。
4. **`log.error` 必须将异常对象 `ex` 作为最后一个参数传入**，以便 Logback 自动提取 `exception.type`、`exception.message`、`exception.stacktrace`、`code.filepath` 与 `code.lineno`。切勿只写 `log.error("失败: " + ex.getMessage())` 而丢弃堆栈！

```java
// 正确示例：INFO 业务日志（中英文清晰描述，自动携带 MDC 中的控制器与链路字段）
log.info("库存预占成功: Inventory reserved for {} (qty={})", sku, qty);

// 正确示例：ERROR 异常日志（最后一个参数传入异常对象，自动填充 exception.* 与 code.* 字段）
try {
    inventoryClient.deductStock(orderId, sku, qty);
} catch (StockLockTimeoutException ex) {
    log.error(
            "库存扣减超时: Inventory reservation timed out for {}",
            sku,
            StructuredArguments.kv("order.id", orderId),
            ex
    );
    throw ex;
}
```

### 7.2 异常堆栈字段提取说明

在 Logback 中配合 `logstash-logback-encoder` 与自定义 `JsonProvider`（或自定义 Throwable 处理），确保抛出异常时输出以下 5 个规范字段：

- `exception.type`：异常类名（如 `com.demo.inventory.exception.StockLockTimeoutException`）
- `exception.message`：异常消息
- `exception.stacktrace`：完整多行堆栈（在单行 JSON 中自动转义为 `\n`）
- `code.filepath`：堆栈首帧或调用点文件名（如 `InventoryLockManager.java`）
- `code.lineno`：对应行号（整数，如 `142`）

---

## 8. Logback JSON 编码器完整配置（`logstash-logback-encoder`）

### 8.1 Maven 依赖

```xml
<!-- 在 pom.xml 中引入 logstash-logback-encoder 依赖 -->
<dependency>
    <groupId>net.logstash.logback</groupId>
    <artifactId>logstash-logback-encoder</artifactId>
    <version>8.0</version>
</dependency>
```

### 8.2 `src/main/resources/logback-spring.xml` 配置示例

```xml
<?xml version="1.0" encoding="UTF-8"?>
<configuration scan="true" scanPeriod="30 seconds">

    <!-- 从 Spring Boot application.yml 读取服务名、部署环境与实例 ID -->
    <springProperty scope="context" name="SERVICE_NAME" source="spring.application.name" defaultValue="order-service"/>
    <springProperty scope="context" name="DEPLOYMENT_ENV" source="loglens.logging.environment" defaultValue="staging"/>
    <springProperty scope="context" name="INSTANCE_ID" source="loglens.logging.instance-id" defaultValue="order-service-local-1"/>

    <!-- 标准输出 JSON Lines Appender（推荐容器化环境使用） -->
    <appender name="JSON_CONSOLE" class="ch.qos.logback.core.ConsoleAppender">
        <encoder class="net.logstash.logback.encoder.LoggingEventCompositeJsonEncoder">
            <providers>
                <!-- 1. 规范时间字段 _time（UTC RFC3339 毫秒格式） -->
                <timestamp>
                    <fieldName>_time</fieldName>
                    <timeZone>UTC</timeZone>
                    <pattern>yyyy-MM-dd'T'HH:mm:ss.SSS'Z'</pattern>
                </timestamp>

                <!-- 2. 规范消息字段 _msg -->
                <message>
                    <fieldName>_msg</fieldName>
                </message>

                <!-- 3. 规范日志级别、Logger 名称与线程名 -->
                <logLevel>
                    <fieldName>severity_text</fieldName>
                </logLevel>
                <loggerName>
                    <fieldName>log.logger</fieldName>
                </loggerName>
                <threadName>
                    <fieldName>thread.name</fieldName>
                </threadName>

                <!-- 4. 固定低基数流字段（与 VictoriaLogs _stream_fields 严格对应） -->
                <pattern>
                    <pattern>
                        {
                          "service.name": "${SERVICE_NAME}",
                          "deployment.environment.name": "${DEPLOYMENT_ENV}",
                          "service.instance.id": "${INSTANCE_ID}"
                        }
                    </pattern>
                </pattern>

                <!-- 5. 透出 MDC 中的链路与控制器字段 -->
                <mdc>
                    <includeMdcKeyName>trace_id</includeMdcKeyName>
                    <includeMdcKeyName>span_id</includeMdcKeyName>
                    <includeMdcKeyName>parent_span_id</includeMdcKeyName>
                    <includeMdcKeyName>request_id</includeMdcKeyName>
                    <includeMdcKeyName>app.controller</includeMdcKeyName>
                    <includeMdcKeyName>app.controller_class</includeMdcKeyName>
                    <includeMdcKeyName>app.handler_method</includeMdcKeyName>
                    <includeMdcKeyName>app.handler_signature</includeMdcKeyName>
                    <includeMdcKeyName>http.route</includeMdcKeyName>
                </mdc>

                <!-- 6. 透出 StructuredArguments.kv(...) 附加字段（如 http.request、http.response、duration_ms） -->
                <arguments/>

                <!-- 7. 异常类名、消息与完整堆栈 -->
                <throwableClassName>
                    <fieldName>exception.type</fieldName>
                    <useSimpleClassName>false</useSimpleClassName>
                </throwableClassName>
                <throwableMessage>
                    <fieldName>exception.message</fieldName>
                </throwableMessage>
                <stackTrace>
                    <fieldName>exception.stacktrace</fieldName>
                    <throwableConverter class="net.logstash.logback.stacktrace.ShortenedThrowableConverter">
                        <!-- 限制单条堆栈最大深度，避免极端递归导致单行日志过大 -->
                        <maxDepthPerThrowable>60</maxDepthPerThrowable>
                        <rootCauseFirst>false</rootCauseFirst>
                    </throwableConverter>
                </stackTrace>

                <!-- 8. 源代码文件与行号（注意：仅建议在 ERROR 或开启异步队列时启用以控制开销） -->
                <callerData>
                    <classFieldName>[ignore]</classFieldName>
                    <methodFieldName>[ignore]</methodFieldName>
                    <fileFieldName>code.filepath</fileFieldName>
                    <lineFieldName>code.lineno</lineFieldName>
                </callerData>
            </providers>
        </encoder>
    </appender>

    <!-- 使用异步队列包装 JSON_CONSOLE，避免磁盘或标准输出阻塞业务请求线程 -->
    <appender name="ASYNC_JSON_CONSOLE" class="ch.qos.logback.classic.AsyncAppender">
        <queueSize>8192</queueSize>
        <discardingThreshold>0</discardingThreshold>
        <includeCallerData>true</includeCallerData>
        <appender-ref ref="JSON_CONSOLE"/>
    </appender>

    <root level="INFO">
        <appender-ref ref="ASYNC_JSON_CONSOLE"/>
    </root>
</configuration>
```

> **性能提示：** `<includeCallerData>true</includeCallerData>` 会触发 JVM 获取调用栈以填充 `code.filepath` 和 `code.lineno`。在超高 QPS 服务中，建议仅在 `ERROR` 日志或异常对象（从 `ex.getStackTrace()[0]` 提取 `getFileName()` 与 `getLineNumber()`）中填充这两个字段，以获得更低的 CPU 开销。

---

## 9. 接入自检清单

上线前请逐项核对以下条目：

- [ ] 单条日志为合法的单行 JSON，且包含 `_time`、`_msg`、`severity_text`、`service.name`、`deployment.environment.name`、`service.instance.id`。
- [ ] `http.request` 内部不含 `method`，`http.response` 内部不含 `status_code`。
- [ ] `http.route` 输出的是路由模板（如 `/api/v1/orders/{orderId}/cancel`），而非包含真实 ID 的路径。
- [ ] `Authorization`、`Cookie`、`password`、`token`、`secret`、`api_key`、`phone`、`card_no` 等敏感字段已脱敏。
- [ ] 上传、下载、二进制载荷与 `text/event-stream` 已跳过 body 采集，超大 body 已正确设置 `body_truncated=true` 与 `body_size`。
- [ ] `HandlerInterceptor.afterCompletion` 与 `TraceContextFilter` 的 `finally` 块均已清理 MDC。
- [ ] 采集器配置的 `_stream_fields` 严格限定为 `deployment.environment.name,service.name,service.instance.id`。
