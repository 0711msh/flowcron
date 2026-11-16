package workerclient

import (
	"Flowcron/internal/executor"
	"Flowcron/internal/model"
	"context"
	"fmt"
	"sync"
	"time"

	"go.uber.org/zap"
)

type Runner struct {
	client         *Client
	registration   RegisterRequest
	heartbeatEvery time.Duration
	logger         *zap.Logger
}

func NewRunner(
	client *Client,
	registration RegisterRequest,
	logger *zap.Logger,
) (*Runner, error) {
	if client == nil || logger == nil {
		return nil, fmt.Errorf("Runner 的 Client 和 Logger 不能为空")
	}
	if registration.WorkerID == "" || registration.MaxConcurrency < 1 {
		return nil, fmt.Errorf("Worker ID 不能为空，并发数必须大于 0")
	}
	return &Runner{
		client:         client,
		registration:   registration,
		heartbeatEvery: 5 * time.Second,
		logger:         logger,
	}, nil
}

func (r *Runner) Run(ctx context.Context) error {
	// 1. 启动注册。
	registerCtx, cancelRegister := context.WithTimeout(ctx, 5*time.Second)
	info, err := r.client.Register(registerCtx, r.registration)
	cancelRegister()
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("Worker 启动注册失败: %w", err)
	}
	if info == nil || info.WorkerID != r.registration.WorkerID ||
		info.MaxConcurrency != r.registration.MaxConcurrency ||
		info.Status != model.WorkerStatusOnline {
		return fmt.Errorf("Worker 注册响应与本地配置或在线状态不一致")
	}
	r.logger.Info("worker registered",
		zap.String("worker_id", info.WorkerID))

	// 2. 准备本地并发资源。
	heartbeatTicker := time.NewTicker(r.heartbeatEvery)
	defer heartbeatTicker.Stop()
	acquireTicker := time.NewTicker(time.Second)
	defer acquireTicker.Stop()

	registry := executor.NewRegistry()
	//控制并发数目
	slots := make(chan struct{}, r.registration.MaxConcurrency)
	var running sync.WaitGroup
	executionCtx := context.WithoutCancel(ctx)
	accepting := true // 只由控制循环读写，不需要锁。

	// 3. 任意返回路径都先等待已有任务，等待期间继续心跳。
	defer func() {
		r.logger.Info("worker stopping")
		done := make(chan struct{})
		go func() {
			running.Wait()
			close(done)
		}()
		for {
			select {
			case <-done:
				r.logger.Info("worker stopped")
				return
			case <-heartbeatTicker.C:
				if _, err := r.heartbeat(executionCtx); err != nil {
					r.logger.Warn("worker draining heartbeat failed", zap.Error(err))
				}
			}
		}
	}()

	// 4. 控制循环只安排任务，不同步执行任务。
	for {
		if ctx.Err() != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil

		case <-heartbeatTicker.C:
			if ctx.Err() != nil {
				return nil
			}
			current, err := r.heartbeat(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return nil
				}
				accepting = false
				r.logger.Warn("worker heartbeat failed", zap.Error(err))
				continue
			}
			// DRAINING 继续心跳，但不再主动领取。
			accepting = current.Status == model.WorkerStatusOnline

		case <-acquireTicker.C:
			if ctx.Err() != nil {
				return nil
			}
			if !accepting {
				continue
			}
			select {
			case slots <- struct{}{}:
			default:
				continue
			}

			acquireCtx, cancelAcquire := context.WithTimeout(ctx, 2*time.Second) //但是ticker一秒一次，这个给两秒？
			response, err := r.client.Acquire(acquireCtx, r.registration.WorkerID)
			cancelAcquire()
			if err != nil {
				<-slots
				if ctx.Err() != nil {
					return nil
				}
				r.logger.Warn("worker acquire failed", zap.Error(err))
				continue
			}
			if response == nil {
				<-slots
				return fmt.Errorf("Acquire 返回空响应")
			}
			if len(response.Items) == 0 {
				<-slots
				continue
			}
			if len(response.Items) != 1 {
				<-slots
				return fmt.Errorf("当前 Acquire 协议要求每次最多返回一个任务")
			}

			// 成功领取的任务即使恰逢 Ctrl+C，也要负责执行和上报。
			item := response.Items[0]
			running.Add(1)
			go func(item AcquireItem) {
				defer running.Done()
				defer func() { <-slots }()

				r.logger.Info("worker task started",
					zap.Uint64("attempt_id", item.AttemptID))
				if err := runOne(executionCtx, r.client, registry,
					r.registration.WorkerID, item); err != nil {
					r.logger.Warn("worker task report failed",
						zap.Uint64("attempt_id", item.AttemptID), zap.Error(err))
					return
				}
				r.logger.Info("worker task report accepted",
					zap.Uint64("attempt_id", item.AttemptID))
			}(item)
		}
	}
}

// 正常运行和停止等待期间复用同一套心跳请求与校验。
func (r *Runner) heartbeat(ctx context.Context) (*WorkerInfo, error) {
	heartbeatCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	current, err := r.client.Heartbeat(heartbeatCtx, r.registration.WorkerID)
	if err != nil {
		return nil, err
	}
	if current == nil || current.WorkerID != r.registration.WorkerID ||
		(current.Status != model.WorkerStatusOnline &&
			current.Status != model.WorkerStatusDraining) {
		return nil, fmt.Errorf("Worker 心跳响应的身份或状态无效")
	}
	return current, nil
}
