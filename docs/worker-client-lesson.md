# Worker Client：封装 Control Plane HTTP

日期：2026-10-14。本文供你手工编写 Go 代码；导师只修改 Markdown。

## 一、这一层在整体流程中的位置

当前 Server 已提供四组 Worker 接口：

```text
POST /internal/v1/workers/register
POST /internal/v1/workers/heartbeat
POST /internal/v1/workers/acquire
POST /internal/v1/workers/attempts/:id/report
```

Runner 不应该在每次执行任务时自己拼 URL、Marshal JSON、判断 HTTP 状态、解析 `code/message/data`。这些都属于 Control Plane Client。

这一层的职责只有：

```text
Go 输入 DTO → JSON 请求 → HTTP → 检查 HTTP 状态和业务 code → JSON 输出 DTO
```

它不负责：

- 选择 Executor。
- 创建任务超时 Context。
- 控制本地并发池。
- 直接访问 MySQL。
- 根据执行错误决定 SUCCESS/FAILED/TIMEOUT。

这些属于 Runner 或 Executor。

## 二、先理解 Server 的响应包裹

Server 的统一响应不是直接返回业务对象，而是：

```json
{
  "code": 0,
  "message": "success",
  "data": {}
}
```

因此 Client 不能直接把响应解码到 `AcquireOutput`。正确顺序是：

```text
先解码 envelope
→ code != 0 时返回业务错误
→ 再把 data 解码到目标 DTO
```

HTTP 200 也不一定代表业务成功：统一错误响应可能使用 400/409/500，但更重要的是成功响应的 `code` 必须为 0。反过来，HTTP 200 + code 0 才是成功条件。

客户端错误要保留状态码和服务端 message，方便日志和重试决策，但不要把 lease token、完整请求正文或密码写进错误日志。

## 三、文件和数据结构

创建目录和文件：

```text
internal/workerclient/types.go
internal/workerclient/client.go
```

### 1. DTO：`types.go`

Client DTO 不要直接复用 Handler 的请求结构。Handler 是 Server 的 HTTP 入站类型；Client 是 Worker 的出站类型。两边字段目前相似，但所有权不同，未来协议版本变化时互不强耦合。

```go
package workerclient

import (
    "encoding/json"

    "Flowcron/internal/model"
)

type RegisterRequest struct {
    WorkerID           string            `json:"worker_id"`
    Hostname           string            `json:"hostname"`
    IP                 string            `json:"ip"`
    Labels             map[string]string `json:"labels"`
    SupportedTaskTypes []model.TaskType  `json:"supported_task_types"`
    MaxConcurrency     int               `json:"max_concurrency"`
    Version            string            `json:"version"`
}

type WorkerInfo struct {
    WorkerID       string            `json:"worker_id"`
    MaxConcurrency int               `json:"max_concurrency"`
    Status         model.WorkerStatus `json:"status"`
}

type AcquireRequest struct {
    WorkerID string `json:"worker_id"`
}

type AcquireItem struct {
    InstanceID     uint64          `json:"instance_id"`
    AttemptID      uint64          `json:"attempt_id"`
    AttemptNo      int             `json:"attempt_no"`
    TaskType       model.TaskType  `json:"task_type"`
    Payload        json.RawMessage `json:"payload"`
    TimeoutSeconds int             `json:"timeout_seconds"`
    LeaseToken     string          `json:"lease_token"`
}

type AcquireResponse struct {
    Items []AcquireItem `json:"items"`
}

type ReportRequest struct {
    WorkerID     string                    `json:"worker_id"`
    InstanceID   uint64                    `json:"instance_id"`
    LeaseToken   string                    `json:"lease_token"`
    Status       model.TaskAttemptStatus   `json:"status"`
    Summary      string                    `json:"summary,omitempty"`
    Result       json.RawMessage           `json:"result,omitempty"`
    ErrorCode    string                    `json:"error_code,omitempty"`
    ErrorMessage string                    `json:"error_message,omitempty"`
}

```

`omitempty` 只影响 Client 编码请求时的零值字段；它不是业务校验。Server 仍然按 status 验证成功结果或失败原因。

`AcquireItem.Payload` 使用 `json.RawMessage`，这样 JSON 对象不会先被解码成 `map[string]any` 再重新编码，避免无意义的类型转换。`LeaseToken` 只在内存 DTO 中传递，不能给它加日志打印或 JSON 输出到用户界面的代码。

## 四、统一请求方法：`client.go`

### 1. Client 和错误类型

```go
package workerclient

import (
    "bytes"
    "context"
    "encoding/json"
    "fmt"
    "io"
    "net/http"
    "net/url"
    "strconv"
    "strings"
    "time"
)

// 当前任务 Payload 没有单独的数据库字段上限，因此客户端只做一个
// 防止异常响应耗尽内存的总响应上限；后续应把协议大小限制显式化。
const responseLimit = 4 << 20 // 4 MiB

type Client struct {
    baseURL    string
    httpClient *http.Client
}

type APIError struct {
    HTTPStatus int
    Code       int
    Message    string
}

func (e *APIError) Error() string {
    return fmt.Sprintf("Worker API 请求失败: http=%d code=%d message=%s",
        e.HTTPStatus, e.Code, e.Message)
}

func NewClient(baseURL string, httpClient *http.Client) (*Client, error) {
    parsed, err := url.Parse(strings.TrimSpace(baseURL))
    if err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.Host == "" {
        return nil, fmt.Errorf("Worker Server 地址必须是带主机的 http/https URL")
    }
    if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
        return nil, fmt.Errorf("Worker Server 地址不能包含用户信息、查询参数或片段")
    }
    if parsed.Path != "" && parsed.Path != "/" {
        return nil, fmt.Errorf("Worker Server 地址应为根地址，不要包含路径")
    }
    parsed.Path = ""
    parsed.RawPath = ""
    if httpClient == nil {
        httpClient = &http.Client{Timeout: 5 * time.Second}
    }
    if httpClient.Timeout <= 0 {
        return nil, fmt.Errorf("http.Client 必须配置有限的 Timeout")
    }
    if parsed.String() == "" {
        return nil, fmt.Errorf("Worker Server 地址不能为空")
    }
    return &Client{baseURL: strings.TrimRight(parsed.String(), "/"), httpClient: httpClient}, nil
}
```

为什么 Client 自己保存 `http.Client`？因为调用方可以配置连接池、代理和 Transport，也可以在手工验收时使用默认客户端。请求级别的超时仍通过 Context 设置，不把一个固定的 Client 全局超时硬编码到所有操作。

`APIError` 不保存响应正文。服务端正文可能包含内部细节，Client 只提取统一错误码和 message。

### 2. 底层 `doJSON`

```go
func (c *Client) doJSON(
    ctx context.Context,
    method string,
    path string,
    requestBody any,
    responseBody any,
) error {
    var body io.Reader
    if requestBody != nil {
        encoded, err := json.Marshal(requestBody)
        if err != nil {
            return fmt.Errorf("编码 Worker API 请求失败: %w", err)
        }
        body = bytes.NewReader(encoded)
    }

    req, err := http.NewRequestWithContext(
        ctx, method, c.baseURL+path, body,
    )
    if err != nil {
        return fmt.Errorf("创建 Worker API 请求失败: %w", err)
    }
    if requestBody != nil {
        req.Header.Set("Content-Type", "application/json")
    }
    req.Header.Set("Accept", "application/json")

    resp, err := c.httpClient.Do(req)
    if err != nil {
        return fmt.Errorf("调用 Worker API 失败: %w", err)
    }
    defer resp.Body.Close()

    raw, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit+1))
    if err != nil {
        return fmt.Errorf("读取 Worker API 响应失败: %w", err)
    }
    if len(raw) > responseLimit {
        if resp.StatusCode < 200 || resp.StatusCode >= 300 {
            return &APIError{
                HTTPStatus: resp.StatusCode,
                Message:    "Worker API 错误响应超过客户端限制",
            }
        }
        return fmt.Errorf("Worker API 响应超过 %d 字节限制", responseLimit)
    }

    var envelope struct {
        Code    *int            `json:"code"`
        Message string          `json:"message"`
        Data    json.RawMessage `json:"data"`
    }
    if err := json.Unmarshal(raw, &envelope); err != nil {
        if resp.StatusCode < 200 || resp.StatusCode >= 300 {
            return &APIError{
                HTTPStatus: resp.StatusCode,
                Message:    "Worker API 返回了无法解析的错误响应",
            }
        }
        return fmt.Errorf("解析 Worker API 响应失败: %w", err)
    }
    if envelope.Code == nil {
        if resp.StatusCode < 200 || resp.StatusCode >= 300 {
            return &APIError{
                HTTPStatus: resp.StatusCode,
                Message:    "Worker API 错误响应缺少 code",
            }
        }
        return fmt.Errorf("Worker API 成功响应缺少 code")
    }

    if resp.StatusCode < 200 || resp.StatusCode >= 300 || *envelope.Code != 0 {
        return &APIError{
            HTTPStatus: resp.StatusCode,
            Code:       *envelope.Code,
            Message:    envelope.Message,
        }
    }
    if responseBody == nil {
        return nil
    }
    if len(envelope.Data) == 0 || string(envelope.Data) == "null" {
        return fmt.Errorf("Worker API 成功响应缺少 data")
    }
    if err := json.Unmarshal(envelope.Data, responseBody); err != nil {
        return fmt.Errorf("解析 Worker API data 失败: %w", err)
    }
    return nil
}
```

这里有几个必须理解的细节：

- `NewRequestWithContext` 让取消/超时能中断 DNS、连接和读取，不只是中断业务代码。
- `io.LimitReader` 配合 `ReadAll` 和“多读 1 字节”检查，防止异常服务端返回超过上限的响应；它不是请求体限制，服务端仍有自己的 `MaxBytesReader`。
- 先解析 envelope 再判断 code，不能只看 HTTP 200。
- `responseBody` 传指针，例如 `&worker` 或 `&output`；传值无法让 JSON 解码写回调用者。
- 当前 Server 所有成功接口都有 `data`。若未来增加 204 No Content，应给 `doJSON` 增加显式 no-content 选项，而不是默默把缺失 data 当成功。

### 3. 四个业务方法

```go
func (c *Client) Register(
    ctx context.Context,
    input RegisterRequest,
) (*WorkerInfo, error) {
    var output WorkerInfo
    err := c.doJSON(ctx, http.MethodPost,
        "/internal/v1/workers/register", input, &output)
    if err != nil {
        return nil, err
    }
    return &output, nil
}

func (c *Client) Heartbeat(
    ctx context.Context,
    workerID string,
) (*WorkerInfo, error) {
    var output WorkerInfo
    err := c.doJSON(ctx, http.MethodPost,
        "/internal/v1/workers/heartbeat",
        struct {
            WorkerID string `json:"worker_id"`
        }{WorkerID: workerID},
        &output,
    )
    if err != nil {
        return nil, err
    }
    return &output, nil
}

func (c *Client) Acquire(
    ctx context.Context,
    workerID string,
) (*AcquireResponse, error) {
    var output AcquireResponse
    err := c.doJSON(ctx, http.MethodPost,
        "/internal/v1/workers/acquire",
        AcquireRequest{WorkerID: workerID}, &output)
    if err != nil {
        return nil, err
    }
    return &output, nil
}

func (c *Client) Report(
    ctx context.Context,
    input ReportRequest,
    attemptID uint64,
) error {
    if attemptID == 0 {
        return fmt.Errorf("Attempt ID 必须大于 0")
    }
    var output struct {
        Accepted bool `json:"accepted"`
    }
    if err := c.doJSON(ctx, http.MethodPost,
        "/internal/v1/workers/attempts/"+
            strconv.FormatUint(attemptID, 10)+"/report",
        input,
        &output,
    ); err != nil {
        return err
    }
    if !output.Accepted {
        return fmt.Errorf("Worker API 响应 accepted=false")
    }
    return nil
}
```

路径参数是 `uint64`，用 `strconv.FormatUint` 转成十进制路径段；不要让调用者传入任意路径字符串。`Report` 还检查响应里的 `accepted`，因为 HTTP 200 和 `code=0` 只表示请求处理成功，协议返回值仍要满足约定。

## 五、请求 Context 怎么传

Client 方法不应该内部偷偷使用 `context.Background()`，而是接受调用方的 ctx：

```go
requestCtx, cancel := context.WithTimeout(
    processCtx,
    5*time.Second,
)
defer cancel()

output, err := client.Acquire(requestCtx, workerID)
```

这样 Runner 停止时可以取消正在等待的 Acquire；单次网络请求超时也不会泄漏 goroutine。

四种请求可以使用不同超时，但先用简单规则即可：

```text
Register：5 秒
Heartbeat：3 秒
Acquire：5 秒
Report：5 秒
```

不要把任务的 `timeout_seconds` 用作 Report HTTP 超时。任务已经超时后，上报仍需要一小段独立时间把 TIMEOUT 写入 Server。

## 六、HTTP 错误和重试边界

Client 这一层只把错误分类，不自动无限重试：

- `context.Canceled`、`context.DeadlineExceeded`：交给 Runner 决定是否停止或稍后重试。
- HTTP 400/409：请求或任务状态问题，盲目重试没有意义。
- HTTP 500、连接断开：可能是临时故障，Runner 可以带退避重试。
- 注册失败：通常阻止 Runner 启动，不要静默进入领取循环。
- 心跳失败：要记录并继续尝试；连续失败最终由服务端 Monitor 标记 OFFLINE。

结果上报的重试尤其重要：网络断开不等于 Server 没提交。重复 Report 必须依赖 Server 事务幂等，而不是 Client 猜测“这次一定没成功”。

## 七、手工编写顺序

1. 创建 `internal/workerclient/types.go`，输入/输出 DTO 与 JSON 标签。
2. 创建 `internal/workerclient/client.go`，先写 `Client`、`APIError`、`NewClient`。
3. 写 `doJSON`，确认 envelope 的 `code/message/data` 结构。
4. 写 Register、Heartbeat、Acquire、Report 四个方法。
5. `gofmt`、`go test ./...`、`go vet ./...`。

这一步不接 Runner、不修改 Server Handler、不写测试。编译通过只能证明 Client 代码没有类型错误，真实 HTTP 验收需要启动 Server、注册 Worker，再依次调用四个方法；你可以后续用一个临时 Worker 命令或 curl 手测，先不要把临时入口混入正式 Server。

## 八、当前设计限制

- `/internal` 仍未认证，Client 暂不发送 Worker API Key；上线前必须补身份认证。
- Client 目前没有注册响应中的完整能力校验，Runner 需要检查 `MaxConcurrency > 0`。
- Server 的 Acquire 每次最多一个任务，Client 不要假设批量领取。
- 还没有 Attempt 心跳、租约过期和重试；Report 的幂等只覆盖同一终态上报。
- 当前 `WorkerInfo` 使用服务端 Worker 的一小部分字段，后续协议版本可增加 `heartbeat_interval` 等配置。

完成这节后，下一节写 Runner 主循环：注册一次、心跳 ticker、Acquire ticker、本地 slots、执行器注册表、结果映射和等待停止。
