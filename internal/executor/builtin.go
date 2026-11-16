package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type BuiltinExecutor struct {
}

type builtinPayload struct {
	Action  string `json:"action"`
	Message string `json:"message"`
	Seconds int    `json:"seconds"`
}

func (e *BuiltinExecutor) Execute(ctx context.Context, input Input) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var payload builtinPayload
	if err := json.Unmarshal(input.Payload, &payload); err != nil {
		return nil, fmt.Errorf("解析 payload 失败: %w", err)
	}

	switch payload.Action {
	case "echo":
		if strings.TrimSpace(payload.Message) == "" {
			return nil, fmt.Errorf("echo action 需要 message 参数")
		}
		output, err := json.Marshal(map[string]string{
			"message": payload.Message,
		})
		if err != nil {
			return nil, fmt.Errorf("编码输出失败: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return &Result{
			Summary: "echo action 执行成功",
			Output:  output,
		}, nil
	case "sleep":
		if payload.Seconds < 1 || payload.Seconds > 300 {
			return nil, fmt.Errorf("sleep seconds 必须在 1 到 300 之间")
		}
		timer := time.NewTimer(time.Duration(payload.Seconds) * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		output, err := json.Marshal(map[string]int{
			"slept_seconds": payload.Seconds,
		})
		if err != nil {
			return nil, fmt.Errorf("编码 sleep 结果失败: %w", err)
		}
		return &Result{Summary: "sleep 执行成功", Output: output}, nil
	case "fail":
		message := strings.TrimSpace(payload.Message)
		if message == "" {
			return nil, fmt.Errorf("fail action 需要 message 参数")
		}
		return nil, fmt.Errorf("builtin fail: %s", message)

	default:
		return nil, fmt.Errorf("不支持的 action: %s", payload.Action)
	}
}
