package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	openaimodel "github.com/cloudwego/eino-ext/components/model/openai"
	"github.com/cloudwego/eino/components/model"
)

// ChatModelConfig 是 FlowCron 对模型连接配置的描述。
// 它不保存当前任务的问题、指令和工具列表。
type ChatModelConfig struct {
	BaseURL string
	APIKey  string
	Model   string
	Timeout time.Duration
}

// NewChatModel 创建可供 Eino Runtime 使用的模型客户端。
// 不在这里运行 Agent，也不在这里执行业务工具。
func NewChatModel(
	ctx context.Context,
	cfg ChatModelConfig,
) (model.ToolCallingChatModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.Model = strings.TrimSpace(cfg.Model)

	if cfg.BaseURL == "" {
		return nil, fmt.Errorf("模型 BaseURL 不能为空")
	}
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("模型 APIKey 不能为空")
	}
	if cfg.Model == "" {
		return nil, fmt.Errorf("真实模型名称不能为空")
	}
	if cfg.Timeout < 0 {
		return nil, fmt.Errorf("模型请求超时不能小于零")
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 60 * time.Second
	}

	chatModel, err := openaimodel.NewChatModel(ctx, &openaimodel.ChatModelConfig{
		BaseURL: cfg.BaseURL,
		APIKey:  cfg.APIKey,
		Model:   cfg.Model,
		Timeout: cfg.Timeout,
	})
	if err != nil {
		return nil, fmt.Errorf("创建 Eino 模型客户端失败: %w", err)
	}

	return chatModel, nil

}
