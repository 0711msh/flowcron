package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/viper"
)

type Config struct {
	App    AppConfig    `mapstructure:"app"`
	Server ServerConfig `mapstructure:"server"`
	MySQL  MySQLConfig  `mapstructure:"mysql"`
	Log    LogConfig    `mapstructure:"log"`
	JWT    JWTConfig    `mapstructure:"jwt"`
}

type AppConfig struct {
	Name        string `mapstructure:"name"`
	Environment string `mapstructure:"environment"`
}

type ServerConfig struct {
	Host                     string `mapstructure:"host"`
	Port                     int    `mapstructure:"port"`
	ReadHeaderTimeoutSeconds int    `mapstructure:"read_header_timeout_seconds"`
	ShutdownTimeoutSeconds   int    `mapstructure:"shutdown_timeout_seconds"`
}

type MySQLConfig struct {
	Host                         string `mapstructure:"host"`
	Port                         int    `mapstructure:"port"`
	Username                     string `mapstructure:"username"`
	Password                     string `mapstructure:"password"`
	Database                     string `mapstructure:"database"`
	Charset                      string `mapstructure:"charset"`
	ParseTime                    bool   `mapstructure:"parse_time"`
	Location                     string `mapstructure:"location"`
	MaxOpenConnections           int    `mapstructure:"max_open_connections"`
	MaxIdleConnections           int    `mapstructure:"max_idle_connections"`
	ConnectionMaxLifetimeMinutes int    `mapstructure:"connection_max_lifetime_minutes"`
}

type LogConfig struct {
	Level  string `mapstructure:"level"`
	Format string `mapstructure:"format"`
}

type JWTConfig struct {
	Secret      string `mapstructure:"secret"`
	Issuer      string `mapstructure:"issuer"`
	ExpireHours int    `mapstructure:"expire_hours"`
}

// ExpireDuration 返回 Token 有效时长。
func (c JWTConfig) ExpireDuration() time.Duration {
	return time.Duration(c.ExpireHours) * time.Hour
}

func (c *ServerConfig) Address() string {
	return c.Host + ":" + strconv.Itoa(c.Port)
}

// ReadHeaderTimeout 返回读取 HTTP 请求头的超时时间。
func (c ServerConfig) ReadHeaderTimeout() time.Duration {
	return time.Duration(c.ReadHeaderTimeoutSeconds) * time.Second
}

// ShutdownTimeout 返回优雅关闭的最长等待时间。
func (c ServerConfig) ShutdownTimeout() time.Duration {
	return time.Duration(c.ShutdownTimeoutSeconds) * time.Second
}

func (c MySQLConfig) DSN() string {
	return fmt.Sprintf(
		"%s:%s@tcp(%s:%d)/%s?charset=%s&parseTime=%t&loc=%s",
		c.Username,
		c.Password,
		c.Host,
		c.Port,
		c.Database,
		c.Charset,
		c.ParseTime,
		c.Location,
	)
}

func (c MySQLConfig) ConnectionMaxLifetime() time.Duration {
	return time.Duration(c.ConnectionMaxLifetimeMinutes) * time.Minute
}

func Load() (*Config, error) {
	configFile := os.Getenv("FLOWCRON_CONFIG_FILE")
	if configFile == "" {
		configFile = "configs/config.local.yaml"
	}
	return LoadFromFile(configFile)
}

func LoadFromFile(configFile string) (*Config, error) {
	v := viper.New()
	v.SetConfigFile(configFile)
	v.SetConfigType("yaml")
	//环境变量设置
	v.SetEnvPrefix("FLOWCRON")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	if err := v.ReadInConfig(); err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}
	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("配置校验失败: %w", err)
	}
	return &cfg, nil
}

func setDefaults(v *viper.Viper) {
	v.SetDefault("app.name", "flowcron")
	v.SetDefault("app.environment", "development")
	v.SetDefault("server.host", "0.0.0.0")
	v.SetDefault("server.port", 8080)
	v.SetDefault("server.read_header_timeout_seconds", 5)
	v.SetDefault("server.shutdown_timeout_seconds", 5)
	v.SetDefault("mysql.host", "127.0.0.1")
	v.SetDefault("mysql.port", 3306)
	v.SetDefault("mysql.username", "root")
	v.SetDefault("mysql.password", "")
	v.SetDefault("mysql.database", "flowcron")
	v.SetDefault("mysql.charset", "utf8mb4")
	v.SetDefault("mysql.parse_time", true)
	v.SetDefault("mysql.location", "Local")
	v.SetDefault("mysql.max_open_connections", 20)
	v.SetDefault("mysql.max_idle_connections", 10)
	v.SetDefault("mysql.connection_max_lifetime_minutes", 30)
	v.SetDefault("log.level", "debug")
	v.SetDefault("log.format", "console")
	v.SetDefault(
		"jwt.secret",
		"flowcron-development-secret-change-me",
	)
	v.SetDefault("jwt.issuer", "flowcron")
	v.SetDefault("jwt.expire_hours", 24)
}

// Validate 检查关键配置是否合法。
// 配置问题应该在程序启动时立即暴露，而不是运行到一半才报错。
func (c *Config) Validate() error {
	if c.App.Name == "" {
		return fmt.Errorf("app.name 不能为空")
	}
	if c.Server.Port <= 0 || c.Server.Port > 65535 {
		return fmt.Errorf("server.port 必须在 1 到 65535 之间")
	}
	if c.Server.ReadHeaderTimeoutSeconds <= 0 {
		return fmt.Errorf("server.read_header_timeout_seconds 必须大于 0")
	}
	if c.Server.ShutdownTimeoutSeconds <= 0 {
		return fmt.Errorf("server.shutdown_timeout_seconds 必须大于 0")
	}
	if c.MySQL.Host == "" {
		return fmt.Errorf("mysql.host 不能为空")
	}
	if c.MySQL.Port <= 0 || c.MySQL.Port > 65535 {
		return fmt.Errorf("mysql.port 必须在 1 到 65535 之间")
	}
	if c.MySQL.Username == "" {
		return fmt.Errorf("mysql.username 不能为空")
	}
	if c.MySQL.Database == "" {
		return fmt.Errorf("mysql.database 不能为空")
	}
	if c.MySQL.MaxOpenConnections <= 0 {
		return fmt.Errorf("mysql.max_open_connections 必须大于 0")
	}
	if c.MySQL.MaxIdleConnections < 0 {
		return fmt.Errorf("mysql.max_idle_connections 不能小于 0")
	}
	if c.MySQL.MaxIdleConnections > c.MySQL.MaxOpenConnections {
		return fmt.Errorf(
			"mysql.max_idle_connections 不能大于 mysql.max_open_connections",
		)
	}
	if c.MySQL.ConnectionMaxLifetimeMinutes <= 0 {
		return fmt.Errorf("mysql.connection_max_lifetime_minutes 必须大于 0")
	}
	if len(c.JWT.Secret) < 32 {
		return fmt.Errorf("jwt.secret 长度不能小于 32 字节")
	}
	if c.JWT.Issuer == "" {
		return fmt.Errorf("jwt.issuer 不能为空")
	}
	if c.JWT.ExpireHours <= 0 {
		return fmt.Errorf("jwt.expire_hours 必须大于 0")
	}
	return nil
}
