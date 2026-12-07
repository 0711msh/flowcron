package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type AgentExecutor struct {
	modelRef string
	runtime  AgentRuntime
	tools    *ToolRegistry
}

type agentTaskPayload struct {
	ModelRef      string   `json:"model_ref"` //是 Flowcron 里的逻辑引用名，可以由项目部署者自己定义。
	Instruction   string   `json:"instruction"`
	Query         string   `json:"query"`
	Tools         []string `json:"tools"`
	MaxIterations int      `json:"max_iterations"`
}

// AgentExecutor 整理出来，准备编码成 JSON、向 Server 上报的任务输出。
type agentTaskOutput struct {
	Text          string `json:"text"`
	Iterations    int    `json:"iterations"`
	ToolCallCount int    `json:"tool_call_count"`
}

// 构造函数
// 构造函数：接收已经创建好的 Runtime 和工具注册表。
func NewAgentExecutor(
	modelRef string,
	runtime AgentRuntime,
	tools *ToolRegistry,
) (*AgentExecutor, error) {
	modelRef = strings.TrimSpace(modelRef)
	if modelRef == "" {
		return nil, fmt.Errorf("Agent 模型别名不能为空")
	}
	if runtime == nil {
		return nil, fmt.Errorf("Agent Runtime 不能为空")
	}
	if tools == nil {
		return nil, fmt.Errorf("Agent 工具注册表不能为空")
	}

	return &AgentExecutor{
		modelRef: modelRef,
		runtime:  runtime,
		tools:    tools,
	}, nil
}

func (e *AgentExecutor) Execute(ctx context.Context, input Input) (*Result, error) {
	if e == nil || e.runtime == nil || e.tools == nil {
		return nil, fmt.Errorf("AgentExecutor 尚未正确初始化")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(input.Payload) == 0 {
		return nil, fmt.Errorf("Agent Payload 不能为空")
	}
	// 解析 Agent 任务的原始 JSON 输入。
	var payload agentTaskPayload
	if err := json.Unmarshal(input.Payload, &payload); err != nil {
		return nil, fmt.Errorf("解析payload失败 %w", err)
	}

	if payload.ModelRef == "" {
		return nil, fmt.Errorf("model_ref 不能为空")
	}
	if payload.ModelRef != e.modelRef {
		return nil, fmt.Errorf("当前 Worker 未配置模型别名: %s", payload.ModelRef)
	}

	instruction := strings.TrimSpace(payload.Instruction)
	if instruction == "" {
		return nil, fmt.Errorf("instruction 不能为空")
	}
	query := strings.TrimSpace(payload.Query)
	if query == "" {
		return nil, fmt.Errorf("query 不能为空")
	}

	maxIterations := payload.MaxIterations
	if maxIterations == 0 {
		maxIterations = 3
	}
	if maxIterations < 1 || maxIterations > 10 {
		return nil, fmt.Errorf("max_iterations 必须在 1 到 10 之间")
	}

	// Payload 只有工具名称；这里把名称转换成 Worker 已注册的真实工具。
	selectedTools, err := e.tools.Select(payload.Tools)
	if err != nil {
		return nil, fmt.Errorf("选择 Agent 工具失败: %w", err)
	}

	// 业务层只描述“要做什么”，Eino 的消息和循环由 Runtime 处理。
	runResult, err := e.runtime.Run(ctx, AgentRequest{
		Instruction:   instruction,
		Query:         query,
		Tools:         selectedTools,
		MaxIterations: maxIterations,
	})
	if err != nil {
		return nil, fmt.Errorf("Agent 执行失败: %w", err)
	}
	if runResult == nil {
		return nil, fmt.Errorf("Agent Runtime 没有返回结果")
	}

	// Runtime 已经整理好结果，Executor 只负责统一输出格式。
	output := agentTaskOutput{
		Text:          runResult.Text,
		Iterations:    runResult.Iterations,
		ToolCallCount: runResult.ToolCallCount,
	}
	rawOutput, err := json.Marshal(output)
	if err != nil {
		return nil, fmt.Errorf("编码 Agent 输出失败: %w", err)
	}

	return &Result{
		Summary: "Agent 执行成功",
		Output:  rawOutput,
	}, nil

}
