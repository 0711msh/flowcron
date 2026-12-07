package reaper

import (
	"Flowcron/internal/model"
	"context"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"
)

//Server 中的“执行超时失联清理员”
// ——Worker 没有正常续租、也没有汇报结果时，它负责把任务从一直 RUNNING 的状态里解救出来。

//run方法在主线中被调用，用于周期性的检查租约过期的attempt并进行处理

type Attemptrepository interface {
	FindRunning(ctx context.Context) ([]model.TaskAttempt, error)

	RecoveryExpired(
		ctx context.Context,
		candidate model.TaskAttempt,
	) error
}

type reaper struct {
	repository Attemptrepository
	logger     *zap.Logger
}

func NewReaper(repository Attemptrepository, logger *zap.Logger) *reaper {
	return &reaper{
		repository: repository,
		logger:     logger,
	}
}

func (re *reaper) Run(ctx context.Context) error {
	//使用ticker周期性的检查

	//启用后立即扫描一次
	err := re.CheckAndHandelRelease(ctx)
	if err != nil {
		re.logger.Error(err.Error())
	}

	ticker := time.NewTicker(5 * time.Second)

	defer ticker.Stop()

	for {
		select {
		case <-ticker.C:
			//ticker到时 开始检查
			err := re.CheckAndHandelRelease(ctx)
			if err != nil {
				re.logger.Error(err.Error())
			}

		case <-ctx.Done():
			//主程序结束
			return nil

		}
	}
}

func (re *reaper) CheckAndHandelRelease(ctx context.Context) error {
	//检查attempt是否存在有租约过期的情况 如果有 做出相应的动作
	//查找处于running状态的过期的attempt
	attempts, err := re.repository.FindRunning(ctx)
	if err != nil {
		return fmt.Errorf("查询过期 Attempt 失败: %w", err)
	}
	var recoveryErr error

	// 处理每一个 Attempt。单条恢复失败不阻塞同一批中的其他候选。
	for _, attempt := range attempts {
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := re.repository.RecoveryExpired(ctx, attempt); err != nil {
			recoveryErr = errors.Join(
				recoveryErr,
				fmt.Errorf("处理过期 Attempt %d 失败: %w", attempt.ID, err),
			)
		}
	}

	return recoveryErr

}
