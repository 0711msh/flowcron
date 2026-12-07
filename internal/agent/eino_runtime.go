package agent

import (
	"context"
	"fmt"
	"strings"

	"Flowcron/internal/executor"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"
)

type EinoAgentRuntime struct {
	chatModel model.BaseChatModel
}

var _ executor.AgentRuntime = (*EinoAgentRuntime)(nil)

func NewEinoAgentRuntime(chatModel model.BaseChatModel) (*EinoAgentRuntime, error) {
	if chatModel == nil {
		return nil, fmt.Errorf("Eino ChatModel 不能为空")
	}
	return &EinoAgentRuntime{chatModel: chatModel}, nil
}

func (r *EinoAgentRuntime) Run(
	ctx context.Context,
	request executor.AgentRequest,
) (*executor.AgentResult, error) {
	if r == nil || r.chatModel == nil {
		return nil, fmt.Errorf("EinoAgentRuntime 尚未正确初始化")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if request.MaxIterations < 1 || request.MaxIterations > 10 {
		return nil, fmt.Errorf("Agent 最大轮数必须在 1 到 10 之间")
	}

	// 继承 Worker 的取消和超时；本方法提前返回时也通知内部执行停止。
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// 把 FlowCron 工具包装成 Eino 可识别、可调用的工具。
	einoTools := make([]tool.BaseTool, 0, len(request.Tools))
	for _, selectedTool := range request.Tools {
		if selectedTool == nil {
			return nil, fmt.Errorf("不能向 Eino 传入空工具")
		}
		einoTools = append(einoTools, &einoTool{inner: selectedTool})
	}

	// 每个任务各建一份配置，避免不同任务的指令和工具列表相互覆盖。
	chatAgent, err := adk.NewChatModelAgent(runCtx, &adk.ChatModelAgentConfig{
		Name:          "flowcron_agent",
		Description:   "执行 FlowCron 的单个 Agent 任务",
		Instruction:   request.Instruction,
		Model:         r.chatModel,
		MaxIterations: request.MaxIterations,
		ToolsConfig: adk.ToolsConfig{
			ToolsNodeConfig: compose.ToolsNodeConfig{
				Tools: einoTools,
			},
		},
	})

	if err != nil {
		return nil, fmt.Errorf("创建 Eino Agent 失败: %w", err)
	}

	runner := adk.NewRunner(runCtx, adk.RunnerConfig{
		Agent:           chatAgent,
		EnableStreaming: false,
	})

	// Instruction 由 ChatModelAgent 加入，不要在这里重复加入 system 消息。

	//使用 Runner 启动 Agent，把 request.Query 作为用户发送的一条消息传进去
	// ，然后得到一个用于接收 Agent 执行事件的迭代器。
	iterator := runner.Run(runCtx, []*schema.Message{
		schema.UserMessage(request.Query),
	})

	result := &executor.AgentResult{}
	hasFinalAnswer := false

	for {
		event, ok := iterator.Next()
		if !ok {
			break
		}
		if event == nil {
			continue
		}
		if event.Err != nil {
			return nil, fmt.Errorf("Eino Agent 运行失败: %w", event.Err)
		}
		if event.Output == nil || event.Output.MessageOutput == nil {
			continue
		}
		message, err := event.Output.MessageOutput.GetMessage()
		if err != nil {
			return nil, fmt.Errorf("读取 Eino 事件消息失败: %w", err)
		}
		// 工具结果也会产生事件，只有模型的 assistant 消息算一轮。
		if message == nil || message.Role != schema.Assistant {
			continue
		}
		result.Iterations++
		result.ToolCallCount += len(message.ToolCalls)

		// 带工具调用的回复只是中间步骤，即使有文字也不能作为最终答案。
		if len(message.ToolCalls) > 0 {
			continue
		}
		result.Text = message.Content
		hasFinalAnswer = true
	}
	// 事件结束不必然意味着业务成功，仍需检查取消和最终答案。
	if err := runCtx.Err(); err != nil {
		return nil, err
	}
	if !hasFinalAnswer || strings.TrimSpace(result.Text) == "" {
		return nil, fmt.Errorf("Eino Agent 没有返回最终文本回答")
	}
	return result, nil

}
