package repository

import (
	"context"

	"knowledge-base-core/internal/types"
)

// IsReferencedByKnowledgeBase accepts only explicit bindings to live documents.
// Text mentioning a handle or physical path is never ownership evidence.
func (r *resourceRepository) IsReferencedByKnowledgeBase(
	ctx context.Context, tenantID uint64, kbID, resourceID string,
) (bool, error) {
	if tenantID == 0 || kbID == "" || resourceID == "" {
		return false, nil
	}
	var count int64
	err := r.db.WithContext(ctx).Table("resource_bindings AS b").
		Joins("JOIN knowledges AS k ON k.id = b.owner_id AND k.tenant_id = b.tenant_id").
		Joins("JOIN knowledge_bases AS kb ON kb.id = k.knowledge_base_id "+
			"AND kb.tenant_id = k.tenant_id AND kb.deleted_at IS NULL").
		Where("b.resource_id = ? AND b.owner_type = ? AND b.tenant_id = ? "+
			"AND k.knowledge_base_id = ? AND k.deleted_at IS NULL",
			resourceID, types.ResourceOwnerKnowledge, tenantID, kbID).Count(&count).Error
	return count > 0, err
}
