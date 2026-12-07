package ratelimit

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

const KeyPrefix = "flowcron:ratelimit:"

type Limiter struct {
	client *redis.Client
}

func New(client *redis.Client) *Limiter {
	return &Limiter{
		client: client,
	}
}

const requestLimit = 10

var limitScript = redis.NewScript(`
	local current = redis.call("GET", KEYS[1])

	-- 已达到上限，不再增加计数，直接拒绝
	if current and tonumber(current) >= tonumber(ARGV[2]) then
		return 0
	end

	-- 未达到上限，计数加一
	local count = redis.call("INCR", KEYS[1])

	-- 第一次创建计数时设置过期时间
	if count == 1 then
		redis.call("PEXPIRE", KEYS[1], ARGV[1])
	end

	return 1
`)

func (l *Limiter) Limitrate(ctx context.Context, key string, expiretime *time.Duration) (bool, error) {
	Key := KeyPrefix + key

	//设置lua脚本 判断当前key是否存在，如果存在，判断value是否大于10，大于10则返回false,小于10返回true并加一，如果不存在则设置value为1并返回true，设置过期时间
	allowed, err := limitScript.Run(
		ctx,
		l.client,
		[]string{Key},
		expiretime.Milliseconds(),
		requestLimit,
	).Int64()
	if err != nil {
		return false, fmt.Errorf("执行 Redis 限流脚本失败: %w", err)
	}

	return allowed == 1, nil

}
