package service

import (
	"Flowcron/internal/pkg/apperror"
	"encoding/json"
	"strings"

	"gorm.io/datatypes"
)

// agentPayloadForCreate 只描述 Server 接收的配置。
// 模型客户端、工具对象和密钥由 Worker 管理，不放在请求体中。
type agentPayloadForCreate struct {
	ModelRef      string   `json:"model_ref"`
	Instruction   string   `json:"instruction"`
	Query         string   `json:"query"`
	Tools         []string `json:"tools"`
	MaxIterations int      `json:"max_iterations"`
}

func validateAgentPayload(raw json.RawMessage) error {
	var payload agentPayloadForCreate
	if err := json.Unmarshal(raw, &payload); err != nil {
		return apperror.InvalidParams("AGENT payload 格式不正确")
	}

	// 当前只接了一个模型别名，对应 Worker main 的 NewAgentExecutor。
	if payload.ModelRef != "support-model" {
		return apperror.InvalidParams("当前 model_ref 只支持 support-model")
	}
	if strings.TrimSpace(payload.Instruction) == "" {
		return apperror.InvalidParams("AGENT instruction 不能为空")
	}
	if strings.TrimSpace(payload.Query) == "" {
		return apperror.InvalidParams("AGENT query 不能为空")
	}

	// 0 表示不显式指定，Worker 的 AgentExecutor 会使用默认值 3。
	if payload.MaxIterations < 0 || payload.MaxIterations > 10 {
		return apperror.InvalidParams("AGENT max_iterations 必须为 0 或 1 到 10")
	}

	// 当前部署只有演示工具。后续新增工具时，再扩展能力目录。
	// 空 tools 合法，表示只允许模型回答、不允许调用工具。
	seen := make(map[string]bool, len(payload.Tools))
	for _, name := range payload.Tools {
		if name != "lookup_policy" {
			return apperror.InvalidParams("当前 AGENT 工具只支持 lookup_policy")
		}
		if seen[name] {
			return apperror.InvalidParams("AGENT tools 不能重复")
		}
		seen[name] = true
	}
	return nil
}

// buildAgentOutputSchema 描述 AgentExecutor 成功返回的固定外层结构。
// text 的内容由模型生成；字段名称和字段类型由我们的执行器保证。

func buildAgentOutputSchema() datatypes.JSON {
	return datatypes.JSON(`{
        "type": "object",
        "properties": {
            "text": {
                "type": "string",
                "description": "Agent 的最终文本回答"
            },
            "iterations": {
                "type": "integer",
                "description": "模型回复轮数"
            },
            "tool_call_count": {
                "type": "integer",
                "description": "模型提出的工具调用数量"
            }
        },
        "required": ["text", "iterations", "tool_call_count"],
        "additionalProperties": false
    }`)
}
