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

const responseLimit = 4 << 20

// 这里是作为worker端，向后端发请求的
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

// 注册、心跳、领取、上报都要做这些事情。
// 如果每个方法都写一遍，会重复很多代码，所以把公共流程收进 doJSON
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

// 请求调用方法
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

// attempt租约请求
func (c *Client) RenewAttempt(
	ctx context.Context,
	attemptID uint64,
	input *RenewAttemptRequest,
) (*RenewAttemptResponse, error) {
	if attemptID == 0 {
		return nil, fmt.Errorf("Attempt ID 必须大于 0")
	}
	if input == nil {
		return nil, fmt.Errorf("续租请求不能为空")
	}

	var output RenewAttemptResponse
	err := c.doJSON(
		ctx,
		http.MethodPost,
		"/internal/v1/workers/attempts/"+
			strconv.FormatUint(attemptID, 10)+"/heartbeat",
		input,
		&output,
	)
	if err != nil {
		return nil, err
	}
	return &output, nil
}
