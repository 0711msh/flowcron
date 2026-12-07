package executor

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

type AgentTool interface {
	//定义agent调用的工具
	Name() string
	Description() string
	Parameters() json.RawMessage
	Call(ctx context.Context, arguments json.RawMessage) (json.RawMessage, error)
}

// 查找相关政策的工具
type LookupPolicyTool struct{}

func (LookupPolicyTool) Name() string {
	return "lookup_policy"
}

func (LookupPolicyTool) Description() string {
	return "查询演示售后规则，仅支持耳机退货主题，不是真实商家政策"
}

func (LookupPolicyTool) Parameters() json.RawMessage {
	//描述参数规则，给模型看的
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"topic": map[string]any{
				"type":        "string",
				"enum":        []string{"耳机退货"},
				"description": "要查询的演示售后主题",
			},
		},
		"required":             []string{"topic"},
		"additionalProperties": false,
	}

	raw, _ := json.Marshal(schema)
	return raw
}

func (LookupPolicyTool) Call(ctx context.Context, arguments json.RawMessage) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// 本工具只有字符串参数，用 map 解析也可以。
	// 更复杂的工具通常为自己的参数单独定义结构体。
	var input map[string]string
	if err := json.Unmarshal(arguments, &input); err != nil {
		return nil, fmt.Errorf("解析 lookup_policy 参数失败: %w", err)
	}
	if len(input) != 1 || strings.TrimSpace(input["topic"]) != "耳机退货" {
		return nil, fmt.Errorf("lookup_policy 仅接受 topic=耳机退货 参数")
	}

	output := map[string]string{
		"topic":  "耳机退货",
		"policy": "演示规则：拆封耳机需先由人工核查商品状态。",
		"source": "demo_only",
	}
	raw, err := json.Marshal(output)
	if err != nil {
		return nil, fmt.Errorf("编码 lookup_policy 结果失败: %w", err)
	}
	return raw, nil
}
