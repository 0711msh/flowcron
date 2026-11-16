package cache

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const workerPresenceKeyPrefix = "flowcron:worker:presence:"

// WorkerPresenceStore 保存 Worker 最近仍有心跳的短期缓存标记。
// MySQL 中的 Worker 状态仍然是最终事实。
type WorkerPresenceStore struct {
	client *redis.Client
}

func NewWorkerPresenceStore(client *redis.Client) *WorkerPresenceStore {
	return &WorkerPresenceStore{client: client}
}

// RefreshOnline 刷新 Worker 在线标记，并通过 TTL 自动清理停止心跳的 Worker。
func (s *WorkerPresenceStore) RefreshOnline(
	ctx context.Context,
	workerID string,
	ttl time.Duration,
) error {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" {
		return fmt.Errorf("Worker ID 不能为空")
	}
	if ttl <= 0 {
		return fmt.Errorf("Worker 在线缓存 TTL 必须大于 0")
	}
	if s == nil || s.client == nil {
		return fmt.Errorf("Redis Worker 在线缓存未初始化")
	}

	key := workerPresenceKeyPrefix + workerID
	if err := s.client.Set(ctx, key, "online", ttl).Err(); err != nil {
		return fmt.Errorf("刷新 Worker 在线缓存失败: %w", err)
	}
	return nil
}

// IsOnline 读取短期在线标记；未命中只代表缓存已过期或缺失，不能取代 MySQL 状态判断。
func (s *WorkerPresenceStore) IsOnline(ctx context.Context, workerID string) (bool, error) {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" {
		return false, fmt.Errorf("Worker ID 不能为空")
	}
	if s == nil || s.client == nil {
		return false, fmt.Errorf("Redis Worker 在线缓存未初始化")
	}

	count, err := s.client.Exists(ctx, workerPresenceKeyPrefix+workerID).Result()
	if err != nil {
		return false, fmt.Errorf("读取 Worker 在线缓存失败: %w", err)
	}
	return count > 0, nil
}
