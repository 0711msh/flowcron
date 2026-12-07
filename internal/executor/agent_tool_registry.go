package executor

import "fmt"

// ToolRegistry 保存 Worker 已经实现的工具。
// 启动时完成注册，运行任务时只读取，不往里面添加或删除工具。
type ToolRegistry struct {
	tools map[string]AgentTool
}

// NewToolRegistry 接收具体工具，使用工具自己的 Name 作为查找键。
func NewToolRegistry(tools ...AgentTool) (*ToolRegistry, error) {
	registry := &ToolRegistry{
		tools: make(map[string]AgentTool),
	}

	for _, tool := range tools {
		if tool == nil {
			return nil, fmt.Errorf("不能注册空工具")
		}

		name := tool.Name()
		if name == "" {
			return nil, fmt.Errorf("工具名称不能为空")
		}
		if _, exists := registry.tools[name]; exists {
			return nil, fmt.Errorf("工具名称重复: %s", name)
		}

		registry.tools[name] = tool
	}

	return registry, nil
}

// Get 根据名称查找工具。ok=false 表示这个工具没有注册。
func (r *ToolRegistry) Get(name string) (AgentTool, bool) {
	if r == nil {
		return nil, false
	}
	tool, ok := r.tools[name]
	return tool, ok
}

// Select 按当前任务的允许列表选择工具。
// 返回顺序与 names 一致，空列表表示本次不允许调用任何工具。
func (r *ToolRegistry) Select(names []string) ([]AgentTool, error) {
	selected := make([]AgentTool, 0, len(names))
	seen := make(map[string]bool)

	for _, name := range names {
		if seen[name] {
			return nil, fmt.Errorf("工具配置重复: %s", name)
		}

		tool, ok := r.Get(name)
		if !ok {
			return nil, fmt.Errorf("Worker 未注册工具: %s", name)
		}

		seen[name] = true
		selected = append(selected, tool)
	}

	return selected, nil
}
