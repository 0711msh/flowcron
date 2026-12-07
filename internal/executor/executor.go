package executor

import (
	"context"
	"encoding/json"
)

type Input struct {
	Payload json.RawMessage
}

type Result struct {
	Summary string
	Output  json.RawMessage
}

type Executor interface {
	Execute(ctx context.Context, input Input) (*Result, error)
}

// agent相关
type AgentRequest struct {
	Instruction   string
	Query         string
	Tools         []AgentTool
	MaxIterations int
}

// Runtime 执行完以后，返回给 AgentExecutor 的结果。
type AgentResult struct {
	Text          string
	Iterations    int
	ToolCallCount int
}

type AgentRuntime interface {
	Run(context.Context, AgentRequest) (*AgentResult, error)
}
