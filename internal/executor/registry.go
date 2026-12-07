package executor

import (
	"Flowcron/internal/model"
	"fmt"
)

type Registry struct {
	executors map[model.TaskType]Executor
}

// 注册的功能对照表
func NewRegistry() *Registry {
	return &Registry{
		executors: map[model.TaskType]Executor{
			model.TaskTypeBuiltin: &BuiltinExecutor{},
		},
	}
}

// 注册器
func (r *Registry) Register(taskType model.TaskType, selected Executor) error {
	if r == nil {
		return fmt.Errorf("执行器注册表不能为空")
	}
	if taskType == "" {
		return fmt.Errorf("任务类型不能为空")
	}
	if selected == nil {
		return fmt.Errorf("执行器不能为空")
	}
	if _, exists := r.executors[taskType]; exists {
		return fmt.Errorf("任务类型已经注册: %s", taskType)
	}
	r.executors[taskType] = selected
	return nil
}

func (r *Registry) Get(taskType model.TaskType) (Executor, bool) {
	if r == nil {
		return nil, false
	}
	selected, ok := r.executors[taskType]
	return selected, ok
}
