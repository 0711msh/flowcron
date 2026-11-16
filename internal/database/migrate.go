package database

import (
	"Flowcron/internal/model"
	"fmt"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

func Migrate(db *gorm.DB, logger *zap.Logger) error {
	logger.Info("开始执行数据库迁移")
	if err := db.AutoMigrate(
		&model.User{},
		&model.TaskDefinition{},
		&model.TaskInstance{},
		&model.TaskAttempt{},
		&model.Worker{},
		&model.WorkflowDefinition{},
		&model.WorkflowVersion{},
		&model.WorkflowNode{},
		&model.WorkflowEdge{},
		&model.WorkflowInstance{},
		&model.WorkflowNodeInstance{},
	); err != nil {
		return fmt.Errorf("迁移表失败: %w", err)
	}
	logger.Info("数据库迁移完成")
	return nil
}
