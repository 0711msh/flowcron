# 阶段 12 第 1 小节：Redis 连接基础

## 为什么先做连接，不马上做缓存

Redis 在这个项目里不是 MySQL 的替代品。MySQL 保存任务、Attempt、工作流等最终事实；Redis 只保存短期数据，例如限流计数、短期幂等键、Worker 在线状态缓存。

如果一开始就把业务代码和 Redis 操作混在一起，后面 Redis 断开时很难判断哪些功能必须失败、哪些功能可以降级。因此第一小节只完成一件事：Server 启动时读取 Redis 配置，建立一个客户端连接，检查 Redis 是否可用，并在关闭时释放连接。

本节完成后，任务执行逻辑不会改变，MySQL 仍然是唯一业务事实来源。

## 本节最终效果

启动 Server 时，流程会变成：

```text
读取配置
  -> 创建 Redis 客户端
  -> Ping Redis
  -> 成功：继续启动 HTTP Server
  -> 失败：启动阶段直接报错，避免运行到一半才发现 Redis 不可用
```

关闭 Server 时：

```text
收到退出信号 -> 关闭 HTTP/调度器/数据库 -> 关闭 Redis 客户端
```

本节不创建任何 Redis Key，也不把任务状态写入 Redis。

## 你需要新增的内容

### 1. 配置模型

在 `internal/config/config.go` 中给总配置增加 `Redis RedisConfig`，并定义：

```go
type RedisConfig struct {
	Addr     string `mapstructure:"addr"`
	Password string `mapstructure:"password"`
	DB       int    `mapstructure:"db"`
}
```

含义：

- `Addr`：Redis 地址，通常是 `127.0.0.1:6379`。
- `Password`：没有密码时为空字符串。
- `DB`：Redis 的逻辑数据库编号，开发环境通常使用 0。

在 `setDefaults` 中加入默认值：

```go
v.SetDefault("redis.addr", "127.0.0.1:6379")
v.SetDefault("redis.password", "")
v.SetDefault("redis.db", 0)
```

在配置校验中检查：

```go
if strings.TrimSpace(c.Redis.Addr) == "" {
	return fmt.Errorf("redis.addr 不能为空")
}
if c.Redis.DB < 0 {
	return fmt.Errorf("redis.db 不能小于 0")
}
```

在 `configs/config.example.yaml` 增加：

```yaml
redis:
  addr: 127.0.0.1:6379
  password: ""
  db: 0
```

### 2. 添加 Redis 客户端依赖

项目使用 `go-redis`。在项目目录执行：

```text
go get github.com/redis/go-redis/v9
```

这一步会更新 `go.mod` 和 `go.sum`。它不是业务代码，只是把 Go 客户端库加入项目。

### 3. 数据库包旁边新增 Redis 连接函数

新建 `internal/database/redis.go`，完整代码如下：

```go
package database

import (
	"context"
	"fmt"

	"Flowcron/internal/config"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

func OpenRedis(ctx context.Context, cfg config.RedisConfig, logger *zap.Logger) (*redis.Client, error) {
	client := redis.NewClient(&redis.Options{
		Addr:     cfg.Addr,
		Password: cfg.Password,
		DB:       cfg.DB,
	})

	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("Redis 连接检查失败: %w", err)
	}

	logger.Info(
		"Redis 连接成功",
		zap.String("addr", cfg.Addr),
		zap.Int("db", cfg.DB),
	)
	return client, nil
}
```

逐行理解：

- `redis.NewClient` 只是创建客户端对象，还不代表 Redis 一定可用。
- `Ping` 才是真正发起连接检查。
- Ping 失败时先 `Close`，避免留下未使用的连接对象。
- Server 只在 Ping 成功后继续启动；这样配置错误或 Redis 未启动会在启动阶段暴露。
- 日志只记录地址和 DB，不记录 Redis 密码。

### 4. 在 `main` 中接入生命周期

在 `database.OpenMysql` 成功后调用：

```go
redisClient, err := database.OpenRedis(context.Background(), config.Redis, logger)
if err != nil {
	logger.Fatal("连接 Redis 失败", zap.Error(err))
}
defer func() {
	if err := redisClient.Close(); err != nil {
		logger.Error("关闭 Redis 客户端失败", zap.Error(err))
	}
}()
```

先不要把 `redisClient` 传给 TaskService 或 WorkRepository，因为本节还没有任何 Redis 业务。先只验证连接生命周期。

## 运行时如何手测

准备一个本地 Redis 服务后启动 Server：

1. Redis 正常运行：Server 应输出“Redis 连接成功”，继续监听 HTTP 端口。
2. Redis 没有运行：Server 应在启动阶段报“连接 Redis 失败”，而不是启动后等某个接口调用才报错。
3. 修改地址为不可达地址：结果同样应是启动失败。
4. Ctrl+C 关闭 Server：应执行 Redis 客户端关闭逻辑。

如果当前电脑还没有 Redis，不要为了完成本节立刻改业务代码。可以先完成配置、依赖和连接函数，等本地 Redis 可用后再做四个场景的手测；没有 Redis 服务时，构建检查仍可先做。

## 本节的设计边界

- Redis 连接失败时，本阶段先选择“启动失败”，因为后续我们还没有定义哪些功能可以降级。
- 任务最终状态不写 Redis；Redis 清空或重启不能导致任务状态丢失。
- 不在 Handler 中直接创建 Redis 客户端；连接由 `main` 创建并在后续通过明确的接口注入。
- 不使用全局变量保存 Redis 客户端，避免测试和关闭流程无法控制。

## 下一小节

下一小节再设计第一个真正的 Redis 用例：Worker 在线状态的短期缓存。先明确 MySQL 的最终状态和 Redis 的临时状态如何配合，再写 Key 格式、TTL 和 Redis 不可用时的降级行为。
