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
	"Flowcron/internal/cache"
	"Flowcron/internal/config"
	"Flowcron/internal/database"
	"Flowcron/internal/logger"
	"Flowcron/internal/ratelimit"
	"Flowcron/internal/reaper"
	"Flowcron/internal/repository"
	"Flowcron/internal/scheduler"
	"Flowcron/internal/service"
	"Flowcron/internal/worker"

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
	redisCtx, cancelRedisPing := context.WithTimeout(context.Background(), 3*time.Second)
	redisClient, err := database.OpenRedis(redisCtx, config.Redis, logger)
	cancelRedisPing()
	if err != nil {
		if sqlDB, dbErr := db.DB(); dbErr == nil {
			_ = sqlDB.Close()
		}
		logger.Fatal("连接 Redis 失败", zap.Error(err))
	}
	defer func() {
		if err := redisClient.Close(); err != nil {
			logger.Error("关闭 Redis 客户端失败", zap.Error(err))
			return
		}
		logger.Info("Redis 客户端已关闭")
	}()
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
	//实例化=======================================================================================
	tokenManager := auth.NewTokenManager(&config.JWT)
	userRepository := repository.NewUserRepository(db)
	userService := service.NewUserService(userRepository, tokenManager)
	authHandler := handler.NewAuthHandler(userService, logger)
	workRepository := repository.NewWorkRepository(db)
	workerPresenceStore := cache.NewWorkerPresenceStore(redisClient)
	workService := service.NewWorkerService(
		workRepository,
		config.Scheduler.HeartbeatTimeout(),
		workerPresenceStore,
		logger,
	)
	workHandler := handler.NewWorkerHandler(workService, logger)
	taskRepository := repository.NewTaskRepository(db)
	taskInstanceRepository := repository.NewTaskInstanceRepository(db)
	taskAttemptRepository :=
		repository.NewTaskAttemptRepository(db)

	schedulerRepository := scheduler.NewRepository(db)

	taskScheduler := scheduler.New(
		schedulerRepository,
		logger,
		config.Scheduler.Interval(),
		config.Scheduler.BatchSize,
	)

	taskService := service.NewTaskService(
		taskRepository,
		taskInstanceRepository,
		taskAttemptRepository,
	)
	workerMonitor := worker.NewMonitor(
		workService,
		logger,
		config.Scheduler.Interval(),
		config.Scheduler.HeartbeatTimeout(),
	)
	workflowVersionRepository := repository.NewWorkflowVersionRepository(db)
	workflowDefinitionRepository := repository.NewWorkflowDefinitionRepository(db)
	workflowNodeRepository := repository.NewNodeRepository(db)
	workflowEdgeRepository := repository.NewEdgeRepository(db)
	workflowRunRepository := repository.NewWorkflowRunRepository(db)

	workflowVersionService := service.NewWorkflowVersionService(
		workflowVersionRepository,
		workflowDefinitionRepository,
		workflowNodeRepository,
		workflowEdgeRepository,
		workflowRunRepository,
		redisClient,
	)
	workflowDefinitionService := service.NewWorkflowDefinitionService(workflowDefinitionRepository)
	workflowHandler := handler.NewWorkflowHandler(workflowDefinitionService, workflowVersionService, logger)
	//租约检查reaper
	reaper := reaper.NewReaper(taskAttemptRepository, logger)
	taskHandler := handler.NewTaskHandler(taskService, logger)
	// 创建并配置 Gin 路由。
	jwtAuthMiddleware := middleware.RequireAuth(tokenManager, logger)
	rateLimiter := ratelimit.New(redisClient)
	router := api.NewRouter(
		logger,
		sqlDB,
		authHandler,
		jwtAuthMiddleware,
		taskHandler,
		workHandler,
		workflowHandler,
		rateLimiter,
	)
	//=====================================================================================================================
	// 创建标准 HTTP Server。
	server := &http.Server{
		Addr:              config.Server.Address(),
		Handler:           router,
		ReadHeaderTimeout: config.Server.ReadHeaderTimeout(),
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

	schedulerDone := make(chan struct{})
	workerMonitorDone := make(chan struct{})
	reaperDone := make(chan struct{})

	if config.Scheduler.Enabled {
		go func() {
			defer close(schedulerDone)
			taskScheduler.Run(stopCtx)
		}()

		go func() {
			defer close(workerMonitorDone)
			workerMonitor.Run(stopCtx)
		}()

	} else {
		close(schedulerDone)
		close(workerMonitorDone)
		logger.Info("Scheduler 已禁用")
	}

	// Reaper 负责租约过期恢复，即使 Scheduler 被禁用也必须运行。
	go func() {
		defer close(reaperDone)
		if err := reaper.Run(stopCtx); err != nil && stopCtx.Err() == nil {
			logger.Error("Reaper 运行失败", zap.Error(err))
		}
	}()

	select {
	case err := <-serverErrCh:
		logger.Error("HTTP Server 运行失败", zap.Error(err))

	case <-stopCtx.Done():
		logger.Info("收到退出信号，正在关闭 FlowCron Server...")
	}

	stop()

	// 最多给正在执行的 HTTP 请求 5 秒钟完成。
	shutdownCtx, cancel := context.WithTimeout(
		context.Background(),
		config.Server.ShutdownTimeout(),
	)
	defer cancel()

	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Printf("FlowCron Server 关闭失败：%v", err)

	}
	select {
	case <-schedulerDone:
		logger.Info("Scheduler 已完成关闭")

	case <-shutdownCtx.Done():
		logger.Warn("等待 Scheduler 关闭超时")
	}

	select {
	case <-workerMonitorDone:
		logger.Info("Worker 离线监控已完成关闭")
	case <-shutdownCtx.Done():
		logger.Warn("等待 Worker 离线监控关闭超时")
	}

	select {
	case <-reaperDone:
		logger.Info("Reaper 已完成关闭")
	case <-shutdownCtx.Done():
		logger.Warn("等待 Reaper 关闭超时")
	}

	log.Println("FlowCron Server 已安全关闭")
}
