package repository

import (
	"Flowcron/internal/model"
	"context"

	"gorm.io/gorm"
)

//我不打扰你了 那你准备干啥呀我也不知道很无聊我刚刚唉看看刑侦小说老公你怎么换桌面了这是ai生成的 我那天想试试gpt的生图能力 那我生你 你是我妈嘿嘿姐姐 妈妈你好呀我快爱死你了呀我也是爱你！我不打扰你了 那我都担心你没事做难受那我真的没事做我也不知道干啥
// 唉 那你要学会习不噗呲（吐血）😣OnO(>﹏<)会不会太商务了没有这么穷的商务人士嘤反正那你要是先走了 那你要是没事做 你要不要看看看看啥扬州酒店之类的哎呀呀那是可以 你是棒不惨不惨拜拜拜拜老婆爱你我爱你

type edgeRepository struct {
	db *gorm.DB
}

func NewEdgeRepository(db *gorm.DB) *edgeRepository {
	return &edgeRepository{db: db}
}

func (r *edgeRepository) CreateEdge(ctx context.Context, edge *model.WorkflowEdge) error {
	return r.db.WithContext(ctx).Create(edge).Error
}

func (r *edgeRepository) FindEdgesByVersionID(ctx context.Context, workflowVersionID uint64) ([]*model.WorkflowEdge, error) {
	var edges []*model.WorkflowEdge
	err := r.db.WithContext(ctx).Where("workflow_version_id = ?", workflowVersionID).Find(&edges).Error
	return edges, err
}
