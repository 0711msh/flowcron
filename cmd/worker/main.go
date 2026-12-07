package main

import (
	"Flowcron/internal/agent"
	"Flowcron/internal/config"
	"Flowcron/internal/executor"
	"Flowcron/internal/logger"
	"Flowcron/internal/model"
	"Flowcron/internal/workerclient"
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"time"
)

func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func run() error {
	serverURL := flag.String("server", "http://127.0.0.1:8080", "server地址")
	workerID := flag.String("worker-id", "worker-local-01", "worker唯一标识")
	concurrency := flag.Int("concurrency", 2, "worker最大并发数量")
	agentConfigFile := flag.String("agent-config", "configs/agent.local.yaml", "Agent 模型 YAML 配置文件路径")

	flag.Parse()

	id := strings.TrimSpace(*workerID)
	if id == "" {
		return fmt.Errorf("worker-id 不能为空")
	}
	if *concurrency < 1 || *concurrency > 1000 {
		return fmt.Errorf("concurrency 必须在 1 到 1000 之间")
	}
	// 先读取本地模型配置，配置错误时立即退出，不打印密钥。
	agentCfg, err := config.LoadAgentFromFile(*agentConfigFile)
	if err != nil {
		return err
	}
	hostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("读取主机名失败: %w", err)
	}

	appLogger, err := logger.New(config.LogConfig{
		Level:  "info",
		Format: "console",
	})
	if err != nil {
		return fmt.Errorf("初始化 Worker 日志失败: %w", err)
	}
	defer func() {
		_ = appLogger.Sync()
	}()

	//新建client
	client, err := workerclient.NewClient(*serverURL, nil)
	if err != nil {
		return fmt.Errorf("初始化 Worker Client 失败: %w", err)

	}

	//agent依赖

	//初始化工具注册表-agent能够调用的工具
	toolRegistry, err := executor.NewToolRegistry(
		executor.LookupPolicyTool{},
	)

	if err != nil {
		return fmt.Errorf("初始化 Agent 工具注册表失败: %w", err)
	}
	//初始化大模型客户端
	chatModel, err := agent.NewChatModel(context.Background(), agent.ChatModelConfig{
		BaseURL: agentCfg.BaseURL,
		APIKey:  agentCfg.APIKey,
		Model:   agentCfg.Model,
		Timeout: time.Duration(agentCfg.TimeoutSeconds) * time.Second,
	})
	if err != nil {
		return fmt.Errorf("初始化 Agent 模型失败: %w", err)
	}

	//初始化eino agent runtime
	agentRuntime, err := agent.NewEinoAgentRuntime(chatModel)
	if err != nil {
		return fmt.Errorf("初始化 Eino Agent Runtime 失败: %w", err)
	}

	//初始化agent执行器
	// 第一个参数 "support-model" 是逻辑别名，必须与任务 payload 的 model_ref 一致
	agentExecutor, err := executor.NewAgentExecutor(
		"support-model",
		agentRuntime,
		toolRegistry,
	)
	if err != nil {
		return fmt.Errorf("初始化 AgentExecutor 失败: %w", err)
	}

	// 5. 初始化执行器总注册表，注册 Agent 执行器
	registry := executor.NewRegistry()
	if err := registry.Register(model.TaskTypeAgent, agentExecutor); err != nil {
		return fmt.Errorf("注册 Agent 执行器失败: %w", err)
	}

	registration := workerclient.RegisterRequest{
		WorkerID:           id,
		Hostname:           hostname,
		IP:                 "127.0.0.1",
		Labels:             map[string]string{"env": "local"},
		SupportedTaskTypes: []model.TaskType{model.TaskTypeBuiltin, model.TaskTypeAgent},
		MaxConcurrency:     *concurrency,
		Version:            "dev",
	}
	runner, err := workerclient.NewRunner(client, registration, appLogger, registry)
	if err != nil {
		return fmt.Errorf("初始化 Worker Runner 失败: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	return runner.Run(ctx)

}
