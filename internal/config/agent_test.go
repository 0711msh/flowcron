package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAgentFromFile(t *testing.T) {
	const valid = "agent:\n  base_url: https://example.invalid/v1\n  api_key: test-only-key\n  model: demo-model\n"
	tests := []struct {
		name    string
		content string
		env     map[string]string
		wantErr bool
	}{
		{name: "读取文件并默认超时", content: valid},
		{name: "环境变量覆盖文件", content: valid, env: map[string]string{
			"BASE_URL": "https://override.invalid/v1", "API_KEY": "override-test-key",
			"MODEL": "override-model", "TIMEOUT_SECONDS": "120",
		}},
		{name: "文件缺少字段时使用环境变量", content: "agent: {}\n", env: map[string]string{
			"BASE_URL": "https://override.invalid/v1", "API_KEY": "override-test-key",
			"MODEL": "override-model", "TIMEOUT_SECONDS": "120",
		}},
		{name: "拒绝空配置", content: "agent: {}\n", wantErr: true},
		{name: "拒绝负超时", content: valid + "  timeout_seconds: -1\n", wantErr: true},
		{name: "拒绝错误字段类型", content: valid + "  timeout_seconds: test-only-secret\n", wantErr: true},
		{name: "拒绝错误YAML", content: "agent: [test-only-secret\n", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, field := range []string{"BASE_URL", "API_KEY", "MODEL", "TIMEOUT_SECONDS"} {
				t.Setenv("FLOWCRON_AGENT_"+field, tt.env[field])
			}
			path := filepath.Join(t.TempDir(), "agent.yaml")
			if err := os.WriteFile(path, []byte(tt.content), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := LoadAgentFromFile(path)
			if tt.wantErr {
				if err == nil {
					t.Fatal("应拒绝无效配置")
				}
				if strings.Contains(err.Error(), "test-only-secret") {
					t.Fatal("错误信息不能包含配置中的敏感值")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tt.env != nil {
				if cfg.BaseURL != tt.env["BASE_URL"] || cfg.APIKey != tt.env["API_KEY"] ||
					cfg.Model != tt.env["MODEL"] || cfg.TimeoutSeconds != 120 {
					t.Fatal("环境变量覆盖没有生效")
				}
			} else if cfg.BaseURL != "https://example.invalid/v1" || cfg.APIKey != "test-only-key" ||
				cfg.Model != "demo-model" || cfg.TimeoutSeconds != 60 {
				t.Fatal("文件读取或默认超时不正确")
			}
		})
	}
}
