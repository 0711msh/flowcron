package model

import (
	"time"

	"gorm.io/datatypes"
)

type WorkerStatus string

const (
	WorkerStatusOnline   WorkerStatus = "ONLINE"
	WorkerStatusDraining WorkerStatus = "DRAINING"
	WorkerStatusOffline  WorkerStatus = "OFFLINE"
)

type Worker struct {
	WorkerID string `gorm:"type:varchar(128);primaryKey" json:"worker_id"`

	Hostname string `gorm:"type:varchar(255);not null" json:"hostname"`
	IP       string `gorm:"type:varchar(45);not null" json:"ip"`

	Labels datatypes.JSON `gorm:"type:json;not null" json:"labels"`

	SupportedTaskTypes datatypes.JSON `gorm:"type:json;not null" json:"supported_task_types"`

	MaxConcurrency int `gorm:"not null" json:"max_concurrency"`
	CurrentRunning int `gorm:"not null;default:0" json:"current_running"`

	Status WorkerStatus `gorm:"type:varchar(16);not null;index" json:"status"`

	Version string `gorm:"type:varchar(64);not null" json:"version"`

	LastHeartbeatAt time.Time `gorm:"not null;index" json:"last_heartbeat_at"`
	StartedAt       time.Time `gorm:"not null" json:"started_at"`

	CreatedAt time.Time `gorm:"not null" json:"created_at"`
	UpdatedAt time.Time `gorm:"not null" json:"updated_at"`
}

func (Worker) TableName() string {
	return "workers"
}
