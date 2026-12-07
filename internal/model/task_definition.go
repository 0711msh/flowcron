package model

import (
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// TaskType 表示任务执行方式。
type TaskType string

const (
	TaskTypeHTTP    TaskType = "HTTP"
	TaskTypeBuiltin TaskType = "BUILTIN"
	TaskTypeAgent TaskType = "AGENT"
)

// ScheduleType 表示任务调度方式。
type ScheduleType string

const (
	ScheduleTypeOnce ScheduleType = "ONCE"
	ScheduleTypeCron ScheduleType = "CRON"
)

// TaskDefinitionStatus 表示任务定义是否参与调度。
type TaskDefinitionStatus string

const (
	TaskDefinitionStatusDisabled TaskDefinitionStatus = "DISABLED"
	TaskDefinitionStatusEnabled  TaskDefinitionStatus = "ENABLED"
)

// TaskDefinition 是用户创建的任务配置。
//
// 它只描述“任务应该怎样执行”，不代表某一次具体执行。
type TaskDefinition struct {
	ID uint64 `gorm:"primaryKey;autoIncrement" json:"id"`

	// UserID 表示任务属于哪个用户。
	UserID uint64 `gorm:"not null;index:idx_task_user_created,priority:1" json:"user_id"`

	Name string `gorm:"type:varchar(128);not null" json:"name"`

	Description string `gorm:"type:varchar(512);not null" json:"description"`

	TaskType TaskType `gorm:"type:varchar(16);not null" json:"task_type"`

	ScheduleType ScheduleType `gorm:"type:varchar(16);not null" json:"schedule_type"`

	// CronExpr 仅在 ScheduleType 为 CRON 时使用。
	CronExpr string `gorm:"type:varchar(128);not null" json:"cron_expr"`

	// ExecuteTime 仅在 ScheduleType 为 ONCE 时使用。
	ExecuteTime *time.Time `json:"execute_time"`

	// Payload 保存不同任务类型的执行参数。
	Payload datatypes.JSON `gorm:"type:json;not null" json:"payload"`

	// OutputSchema 描述任务成功执行后可能返回的 JSON 字段和类型。
	// 它是编辑工作流时提供变量选择的结构定义，不是某次执行的真实结果。
	OutputSchema datatypes.JSON `gorm:"type:json" json:"output_schema"`

	TimeoutSeconds int `gorm:"not null;default:60" json:"timeout_seconds"`

	MaxRetry int `gorm:"not null;default:0" json:"max_retry"`

	RetryIntervalSeconds int `gorm:"not null;default:10" json:"retry_interval_seconds"`

	Status TaskDefinitionStatus `gorm:"type:varchar(16);not null;default:'DISABLED';index:idx_task_status_next_run,priority:1" json:"status"`

	// NextRunTime 表示调度器下一次应该生成任务实例的时间。
	NextRunTime *time.Time `gorm:"index:idx_task_status_next_run,priority:2" json:"next_run_time"`

	LastRunTime *time.Time `json:"last_run_time"`

	CreatedAt time.Time `gorm:"not null;index:idx_task_user_created,priority:2" json:"created_at"`

	UpdatedAt time.Time `gorm:"not null" json:"updated_at"`

	// DeletedAt 用于逻辑删除。GORM 默认查询会自动排除已删除的任务。
	DeletedAt gorm.DeletedAt `gorm:"index" json:"-"`
}

// TableName 显式指定数据库表名。
func (TaskDefinition) TableName() string {
	return "task_definitions"
}
