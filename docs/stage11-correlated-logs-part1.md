# 阶段 11 第 1 小节：先看懂一条请求日志

## 先别管整条任务链

最终我们希望开发者在启动 Server 的终端里，看到类似下面的一行：

```text
2026-11-10T10:30:12.450+0800  INFO  HTTP 请求完成  {"request_id":"c2f...","method":"POST","path":"/api/v1/tasks/7/run","status":200,"duration":"3ms"}
```

它不是给最终用户看的页面，也不是数据库记录。它是 Server 处理完一次 HTTP 请求后，写到进程标准输出（通常就是运行 Server 的终端）的一条记录。以后部署到服务器时，容器或进程管理工具会收集这些输出，供开发者搜索。

一行里可以先这样理解：

- 前面的时间和 `INFO` 是 Zap 自动加的：什么时候写、这条日志是什么级别。
- `HTTP 请求完成` 是这条日志的事件名称：告诉我们“发生了一次请求，而且现在处理结束了”。
- 花括号里是可搜索的字段：请求 ID、请求方法、接口路径、HTTP 状态码和耗时。
- `request_id` 是本次请求的临时编号。用户再发一次请求，会得到另一个编号。

当前项目已记录 method、path、status、duration、client_ip、response_size；所以我们并不是从零造日志，只是给现有这一行增加编号。

## 现在代码实际上做了什么

`internal/api/router.go` 把 `RequestLogger` 注册成 Gin 中间件。它先记下开始时间，调用 `c.Next()` 让后面的中间件和 Handler 处理请求，等它们返回后再写日志。因此每次请求处理完，Zap 会写一行“HTTP 请求完成”。

项目还注册了 Gin 自带的 `gin.Logger()`，所以一次请求可能额外看到一行 Gin 的访问日志。这是两个不同的记录器。我们本节只关注 Zap 输出的“HTTP 请求完成”这一行，不需要先清理另一行。

目前配置 `log.format: console`，因此终端上是便于人阅读的格式。如果配置成 `json`，同一组字段会以 JSON 形式输出，更方便日志平台筛选；记录的业务信息没有变化，只是外观不同。

## 本节只做一个小目标

给每次 HTTP 请求生成一个 ID，并让同一个 ID 同时出现在：

1. Server 的“HTTP 请求完成”日志中，开发者可以在终端里按 ID 搜索。
2. HTTP 响应头 `X-Request-ID` 中，调用接口的人可以从浏览器开发者工具或 API 工具里看到它；报错时可以把它提供给开发者排查。

先由 Server 自己生成 ID，不读取客户端传来的 ID，避免现在就引入校验外部输入的额外问题。当前只做到 RequestLogger，不把 ID 传进 Service，也不改 Task、Worker 或 Workflow 的业务逻辑。等这一小步你理解并完成后，下一节再学习 Gin Context 怎样在同一次请求中传递这个 ID。

## 手把手完成本节

目标文件是 `internal/api/middleware/logger.go`。我们按顺序理解并修改，不需要先理解 Worker、Attempt 或工作流。

### 第 1 步：先认出中间件的请求入口

目前函数的骨架是：

```go
func RequestLogger(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		startTime := time.Now()
		c.Next()
		// 请求处理结束后写日志
	}
}
```

Gin 会对每个进入 Server 的 HTTP 请求调用里面的函数一次。`c` 是“当前这一次请求”的上下文；请求 A 和请求 B 会分别执行一次，因此函数里的局部变量也各自独立。

`c.Next()` 可以先理解为“让后面的中间件和接口处理函数继续工作”。它返回时，请求处理已经结束，所以现有代码在它后面计算耗时并写日志。

### 第 2 步：加入生成 ID 的工具

在 import 区域增加：

```go
"github.com/google/uuid"
```

完整 import 区域会变成：

```go
import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)
```

`uuid.NewString()` 会生成一个新的、很难重复的文本编号。这里不自己拼时间戳，是因为两个请求可能在非常接近的时间到达；UUID 更适合作为请求编号。

项目当前的依赖树里已有 `github.com/google/uuid`。如果编译提示 `go.mod` 需要更新，在项目目录运行 `go mod tidy`，它会把当前直接使用的依赖登记好。

### 第 3 步：每次请求刚进入时生成编号

在 `startTime := time.Now()` 下面增加：

```go
requestID := uuid.NewString()
```

这个变量只属于当前 HTTP 请求。它后面会被两处使用：设置响应头，以及写入日志。

### 第 4 步：把编号放进 HTTP 响应头

紧接着增加：

```go
c.Header("X-Request-ID", requestID)
```

完整位置如下：

```go
startTime := time.Now()
requestID := uuid.NewString()
c.Header("X-Request-ID", requestID)

// 先执行后续中间件和最终的接口处理函数。
c.Next()
```

必须在 `c.Next()` 之前设置响应头，因为 Handler 可能在 `c.Next()` 过程中已经把响应发给调用方。响应发出后再设置响应头就太晚了。

### 第 5 步：把同一个编号写进 Zap 日志

在 `logger.Info` 的字段列表里增加：

```go
zap.String("request_id", requestID),
```

例如：

```go
logger.Info(
	"HTTP 请求完成",
	zap.String("request_id", requestID),
	zap.String("method", c.Request.Method),
	zap.String("path", c.Request.URL.Path),
	zap.Int("status", c.Writer.Status()),
	zap.Duration("duration", duration),
	zap.String("client_ip", c.ClientIP()),
	zap.Int("response_size", c.Writer.Size()),
)
```

注意：响应头和日志使用的是同一个局部变量 `requestID`，所以值必然相同。不要在写日志时再调用一次 `uuid.NewString()`，否则日志和响应头会变成两个不同编号。

### 本节最终文件

完成后，`internal/api/middleware/logger.go` 应该是：

```go
package middleware

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.uber.org/zap"
)

// RequestLogger 使用 Zap 记录每一次 HTTP 请求。
func RequestLogger(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		startTime := time.Now()
		requestID := uuid.NewString()
		c.Header("X-Request-ID", requestID)

		// 先执行后续中间件和最终的接口处理函数。
		c.Next()

		duration := time.Since(startTime)
		logger.Info(
			"HTTP 请求完成",
			zap.String("request_id", requestID),
			zap.String("method", c.Request.Method),
			zap.String("path", c.Request.URL.Path),
			zap.Int("status", c.Writer.Status()),
			zap.Duration("duration", duration),
			zap.String("client_ip", c.ClientIP()),
			zap.Int("response_size", c.Writer.Size()),
		)
	}
}
```

## 怎么亲眼确认它生效

1. 启动 Server，然后调用一次 `GET /health`。
2. 在启动 Server 的终端里找到 Zap 的 `HTTP 请求完成` 记录，确认它多了 `request_id`。
3. 在 API 调用工具的响应 Headers 中找到 `X-Request-ID`。
4. 对照两个值，确认完全相同。

例如终端记录中是 `request_id=7f...`，响应头也应是 `X-Request-ID: 7f...`。本节完成后，我们只证明“请求日志能对应到某次 HTTP 请求”；它还没有把 Handler、任务执行和 Worker 串起来，那是后续小节再做的事。

下一小节才会讲如何把 request_id 放进 Gin Context，让同一个请求中的 Handler 也能读取它。之后再逐步处理 task_instance_id 和 attempt_id；它们是任务运行编号，不是 request_id。
