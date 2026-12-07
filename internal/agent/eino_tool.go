package agent

import (
	"Flowcron/internal/executor"
	"context"
	"encoding/json"
	"fmt"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"
	"github.com/eino-contrib/jsonschema"
)

type einoTool struct{ inner executor.AgentTool }

var _ tool.InvokableTool = (*einoTool)(nil)

func (t *einoTool) Info(ctx context.Context) (*schema.ToolInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var params jsonschema.Schema
	if err := json.Unmarshal(t.inner.Parameters(), &params); err != nil {
		return nil, fmt.Errorf("读取工具 %s 的参数说明: %w", t.inner.Name(), err)
	}
	return &schema.ToolInfo{
		Name: t.inner.Name(), Desc: t.inner.Description(),
		ParamsOneOf: schema.NewParamsOneOfByJSONSchema(&params),
	}, nil
}

func (t *einoTool) InvokableRun(ctx context.Context, args string, _ ...tool.Option) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	raw := json.RawMessage(args)
	if !json.Valid(raw) {
		return "", fmt.Errorf("工具 %s 收到无效 JSON", t.inner.Name())
	}
	out, err := t.inner.Call(ctx, raw)
	if err != nil {
		return "", fmt.Errorf("调用 %s: %w", t.inner.Name(), err)
	}
	if !json.Valid(out) {
		return "", fmt.Errorf("工具 %s 返回无效 JSON", t.inner.Name())
	}
	return string(out), nil
}
