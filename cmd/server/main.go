package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"Flowcron/internal/api"
)

func main() {
	// 创建并配置 Gin 路由。
	router := api.NewRouter()

	// 创建标准 HTTP Server。
	server := &http.Server{
		Addr:              ":8080",
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
	}

	// 用于接收 HTTP Server 启动或运行过程中产生的错误。
	serverErrCh := make(chan error, 1)

	// ListenAndServe 会阻塞当前 goroutine，
	// 因此需要在新的 goroutine 中启动 HTTP 服务。
	go func() {
		log.Printf("FlowCron Server 正在启动，监听地址：http://localhost%s", server.Addr)

		if err := server.ListenAndServe(); err != nil &&
			!errors.Is(err, http.ErrServerClosed) {
			serverErrCh <- err
		}
	}()

	// 创建一个能够监听操作系统退出信号的 Context。
	//
	// 当用户按下 Ctrl+C，或者进程收到 SIGTERM 时，
	// stopCtx.Done() 会收到通知。
	stopCtx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	select {
	case err := <-serverErrCh:
		log.Fatalf("HTTP Server 运行失败：%v", err)

	case <-stopCtx.Done():
		log.Println("收到退出信号，正在关闭 FlowCron Server...")
	}

	// 最多给正在执行的 HTTP 请求 5 秒钟完成。
	shutdownCtx, cancel := context.WithTimeout(
		context.Background(),
		5*time.Second,
	)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("FlowCron Server 关闭失败：%v", err)
		return
	}

	log.Println("FlowCron Server 已安全关闭")
}
