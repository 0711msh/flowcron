package scheduler

import (
	"context"
	"time"

	"go.uber.org/zap"
)

type DueTaskProcessor interface {
	ProcessDueTasks(
		ctx context.Context,
		now time.Time,
		limit int,
	) (int, error)
}

type Scheduler struct {
	processor DueTaskProcessor
	logger    *zap.Logger
	interval  time.Duration
	batchSize int
}

func New(
	processor DueTaskProcessor,
	logger *zap.Logger,
	interval time.Duration,
	batchSize int,
) *Scheduler {
	return &Scheduler{
		processor: processor,
		logger:    logger,
		interval:  interval,
		batchSize: batchSize,
	}
}

func (s *Scheduler) Run(ctx context.Context) {
	s.logger.Info(
		"Scheduler 已启动",
		zap.Duration("interval", s.interval),
		zap.Int("batch_size", s.batchSize),
	)

	s.tick(ctx) //咔哒--扫描一轮

	ticker := time.NewTicker(s.interval) //每隔interval发出一个信号
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			s.logger.Info("Scheduler 已停止")
			return
		case <-ticker.C:
			s.tick(ctx)
		}

	}
}

func (s *Scheduler) tick(ctx context.Context) {
	processed, err := s.processor.ProcessDueTasks(ctx, time.Now().UTC(), s.batchSize)
	if err != nil {
		if ctx.Err() != nil {
			return
		}

		s.logger.Error(
			"Scheduler 部分或全部任务处理失败",
			zap.Int("processed", processed),
			zap.Error(err),
		)
		return
	}
	if processed > 0 {
		s.logger.Info(
			"Scheduler 已处理到期任务",
			zap.Int("processed", processed),
		)
	}
}
