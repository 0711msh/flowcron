package worker

import (
	"context"
	"time"

	"go.uber.org/zap"
)

//定义结构------------------------------------------------------------------------------

type WorkerMonitorService interface {
	MarkOffline(
		ctx context.Context,
		timeout time.Duration,
	) (int64, error)
}

type Monitor struct {
	service  WorkerMonitorService
	logger   *zap.Logger
	interval time.Duration
	timeout  time.Duration
}

func NewMonitor(
	service WorkerMonitorService,
	logger *zap.Logger,
	interval time.Duration,
	timeout time.Duration,
) *Monitor {
	return &Monitor{
		service:  service,
		logger:   logger,
		interval: interval,
		timeout:  timeout,
	}
}

// 启动监控-------------------------------------------------------------------------
func (m *Monitor) Run(ctx context.Context) {
	m.logger.Info(
		"Worker 离线监控已启动",
		zap.Duration("interval", m.interval),
		zap.Duration("timeout", m.timeout),
	)

	m.tick(ctx)

	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			m.logger.Info("Worker 离线监控已停止")
			return
		case <-ticker.C:
			m.tick(ctx)
		}
	}
}

func (m *Monitor) tick(ctx context.Context) {
	count, err := m.service.MarkOffline(ctx, m.timeout)
	if err != nil {
		if ctx.Err() != nil {
			return
		}

		m.logger.Error(
			"扫描离线 Worker 失败",
			zap.Error(err),
		)
		return
	}

	if count > 0 {
		m.logger.Warn(
			"发现离线 Worker",
			zap.Int64("count", count),
		)
	}
}
