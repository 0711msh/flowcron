package executor

import "Flowcron/internal/model"

type Registry struct {
	executors map[model.TaskType]Executor
}

//注册的功能对照表
func NewRegistry() *Registry {
	return &Registry{
		executors: map[model.TaskType]Executor{
			model.TaskTypeBuiltin: &BuiltinExecutor{},
		},
	}
}

func (r *Registry) Get(taskType model.TaskType) (Executor, bool) {
	if r == nil {
		return nil, false
	}
	selected, ok := r.executors[taskType]
	return selected, ok
}
