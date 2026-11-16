package main

import (
	"Flowcron/internal/config"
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

	flag.Parse()

	id := strings.TrimSpace(*workerID)
	if id == "" {
		return fmt.Errorf("worker-id 不能为空")
	}
	if *concurrency < 1 || *concurrency > 1000 {
		return fmt.Errorf("concurrency 必须在 1 到 1000 之间")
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

	registration := workerclient.RegisterRequest{
		WorkerID:           id,
		Hostname:           hostname,
		IP:                 "127.0.0.1",
		Labels:             map[string]string{"env": "local"},
		SupportedTaskTypes: []model.TaskType{model.TaskTypeBuiltin},
		MaxConcurrency:     *concurrency,
		Version:            "dev",
	}
	runner, err := workerclient.NewRunner(client, registration, appLogger)
	if err != nil {
		return fmt.Errorf("初始化 Worker Runner 失败: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	return runner.Run(ctx)

}
