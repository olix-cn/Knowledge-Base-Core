package repository

import (
	"context"

	"gorm.io/gorm"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

type kbShareRepository struct {
	db *gorm.DB
}

// NewKBShareRepository creates a new knowledge base share repository.
func NewKBShareRepository(db *gorm.DB) interfaces.KBShareRepository {
	return &kbShareRepository{db: db}
}

// DeleteByKnowledgeBaseID soft deletes all share records for a knowledge base.
func (r *kbShareRepository) DeleteByKnowledgeBaseID(ctx context.Context, kbID string) error {
	return r.db.WithContext(ctx).Where("knowledge_base_id = ?", kbID).Delete(&types.KnowledgeBaseShare{}).Error
}
