package config

import (
	"fmt"
	"strings"

	"github.com/spf13/viper"
)

// AgentConfig 保存 Worker 使用的模型连接配置，不包含任务的问题和指令。
type AgentConfig struct {
	BaseURL        string `mapstructure:"base_url"`
	APIKey         string `mapstructure:"api_key"`
	Model          string `mapstructure:"model"`
	TimeoutSeconds int    `mapstructure:"timeout_seconds"`
}

// LoadAgentFromFile 读取独立的 Agent YAML 配置。
// 显式绑定环境变量，确保文件未填写某字段时也能用环境变量覆盖。
func LoadAgentFromFile(path string) (*AgentConfig, error) {
	v := viper.New()
	v.SetConfigFile(path)
	v.SetConfigType("yaml")
	v.SetDefault("agent.timeout_seconds", 60)
	for _, field := range []string{"base_url", "api_key", "model", "timeout_seconds"} {
		if err := v.BindEnv("agent."+field, "FLOWCRON_AGENT_"+strings.ToUpper(field)); err != nil {
			return nil, fmt.Errorf("绑定 Agent 环境变量失败: %w", err)
		}
	}
	if err := v.ReadInConfig(); err != nil {
		// 不把 YAML 解析错误中的原文写入日志，避免暴露密钥。
		return nil, fmt.Errorf("读取 Agent 配置文件 %q 失败，请检查文件是否存在、可读且为合法 YAML", path)
	}
	var file struct {
		Agent AgentConfig `mapstructure:"agent"`
	}
	if err := v.Unmarshal(&file); err != nil {
		return nil, fmt.Errorf("解析 Agent 配置失败，请检查字段类型，timeout_seconds 必须为整数")
	}
	cfg := file.Agent
	cfg.BaseURL = strings.TrimSpace(cfg.BaseURL)
	cfg.APIKey = strings.TrimSpace(cfg.APIKey)
	cfg.Model = strings.TrimSpace(cfg.Model)
	if cfg.BaseURL == "" || cfg.BaseURL == "REPLACE_WITH_BASE_URL" {
		return nil, fmt.Errorf("请填写 agent.base_url 或 FLOWCRON_AGENT_BASE_URL")
	}
	if cfg.APIKey == "" || cfg.APIKey == "REPLACE_WITH_API_KEY" {
		return nil, fmt.Errorf("请填写 agent.api_key 或 FLOWCRON_AGENT_API_KEY")
	}
	if cfg.Model == "" || cfg.Model == "REPLACE_WITH_MODEL_NAME" {
		return nil, fmt.Errorf("请填写 agent.model 或 FLOWCRON_AGENT_MODEL")
	}
	if cfg.TimeoutSeconds < 1 || cfg.TimeoutSeconds > 86400 {
		return nil, fmt.Errorf("agent.timeout_seconds 必须在 1 到 86400 秒之间")
	}
	return &cfg, nil
}
