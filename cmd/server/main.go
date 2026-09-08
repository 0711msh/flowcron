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
	"Flowcron/internal/api/handler"
	"Flowcron/internal/api/middleware"
	"Flowcron/internal/auth"
	"Flowcron/internal/config"
	"Flowcron/internal/database"
	"Flowcron/internal/logger"
	"Flowcron/internal/repository"
	"Flowcron/internal/service"

	"go.uber.org/zap"
)

func main() {
	config, err := config.Load()
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}

	logger, err := logger.New(config.Log)
	if err != nil {
		log.Fatalf("创建日志记录器失败: %v", err)
	}
	defer func() {
		// Sync 会尽量将缓冲区中的日志刷到输出设备。
		// 某些操作系统终端可能返回可忽略的 Sync 错误，
		// 这里不把它当作程序运行失败。
		_ = logger.Sync()
	}()

	db, err := database.OpenMysql(context.Background(), config.MySQL, logger)
	if err != nil {
		logger.Fatal("连接数据库失败", zap.Error(err))
	}
	if err := database.Migrate(db, logger); err != nil {
		logger.Fatal("数据库迁移失败", zap.Error(err))
	}
	sqlDB, err := db.DB()
	if err != nil {
		logger.Fatal("获取数据库实例失败", zap.Error(err))
	}
	// main 返回前释放数据库连接池。
	defer func() {
		if err := sqlDB.Close(); err != nil {
			logger.Error(
				"关闭 MySQL 连接池失败",
				zap.Error(err),
			)
			return
		}
		logger.Info("MySQL 连接池已关闭")
	}()

	tokenManager := auth.NewTokenManager(&config.JWT)
	userRepository := repository.NewUserRepository(db)
	userService := service.NewUserService(userRepository, tokenManager)
	authHandler := handler.NewAuthHandler(userService, logger)

	taskRepository := repository.NewTaskRepository(db)
	taskService := service.NewTaskService(taskRepository)
	taskHandler := handler.NewTaskHandler(taskService, logger)
	// 创建并配置 Gin 路由。
	jwtAuthMiddleware := middleware.RequireAuth(tokenManager, logger)
	router := api.NewRouter(logger, sqlDB, authHandler, jwtAuthMiddleware, taskHandler)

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
