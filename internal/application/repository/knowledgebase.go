package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

var ErrKnowledgeBaseNotFound = errors.New("knowledge base not found")

// knowledgeBaseRepository implements the KnowledgeBaseRepository interface
type knowledgeBaseRepository struct {
	db *gorm.DB
}

// NewKnowledgeBaseRepository creates a new knowledge base repository
func NewKnowledgeBaseRepository(db *gorm.DB) interfaces.KnowledgeBaseRepository {
	return &knowledgeBaseRepository{db: db}
}

// CreateKnowledgeBase creates a new knowledge base
func (r *knowledgeBaseRepository) CreateKnowledgeBase(ctx context.Context, kb *types.KnowledgeBase) error {
	return r.db.WithContext(ctx).Create(kb).Error
}

// GetKnowledgeBaseByID gets a knowledge base by id (no tenant scope; caller must enforce isolation where needed)
func (r *knowledgeBaseRepository) GetKnowledgeBaseByID(ctx context.Context, id string) (*types.KnowledgeBase, error) {
	var kb types.KnowledgeBase
	if err := r.db.WithContext(ctx).Where("id = ?", id).First(&kb).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrKnowledgeBaseNotFound
		}
		return nil, err
	}
	return &kb, nil
}

// GetKnowledgeBaseByIDAndTenant gets a knowledge base by id only if it belongs to the given tenant (enforces tenant isolation)
func (r *knowledgeBaseRepository) GetKnowledgeBaseByIDAndTenant(ctx context.Context, id string, tenantID uint64) (*types.KnowledgeBase, error) {
	var kb types.KnowledgeBase
	if err := r.db.WithContext(ctx).Where("id = ? AND tenant_id = ?", id, tenantID).First(&kb).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrKnowledgeBaseNotFound
		}
		return nil, err
	}
	return &kb, nil
}

// GetKnowledgeBaseByIDs gets knowledge bases by multiple ids
func (r *knowledgeBaseRepository) GetKnowledgeBaseByIDs(ctx context.Context, ids []string) ([]*types.KnowledgeBase, error) {
	if len(ids) == 0 {
		return []*types.KnowledgeBase{}, nil
	}
	var kbs []*types.KnowledgeBase
	if err := r.db.WithContext(ctx).Where("id IN ?", ids).Find(&kbs).Error; err != nil {
		return nil, err
	}
	return kbs, nil
}

// ListKnowledgeBases lists all knowledge bases
func (r *knowledgeBaseRepository) ListKnowledgeBases(ctx context.Context) ([]*types.KnowledgeBase, error) {
	var kbs []*types.KnowledgeBase
	if err := r.db.WithContext(ctx).Find(&kbs).Error; err != nil {
		return nil, err
	}
	return kbs, nil
}

// ListKnowledgeBasesByTenantID lists all knowledge bases by tenant id.
func (r *knowledgeBaseRepository) ListKnowledgeBasesByTenantID(
	ctx context.Context, tenantID uint64,
) ([]*types.KnowledgeBase, error) {
	var kbs []*types.KnowledgeBase
	if err := r.db.WithContext(ctx).Where("tenant_id = ? AND is_temporary = ?", tenantID, false).
		Order("created_at DESC").Find(&kbs).Error; err != nil {
		return nil, err
	}
	return kbs, nil
}

// Writers that finish before a soft delete must be visible to the cleanup
// job. Writers that arrive afterwards must not add data to a hidden KB.
func assertKnowledgeBaseActive(tx *gorm.DB, tenantID uint64, kbID string) error {
	var kb types.KnowledgeBase
	err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id").
		Where("id = ? AND tenant_id = ?", kbID, tenantID).Take(&kb).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrKnowledgeBaseNotFound
	}
	return err
}

func createInKnowledgeBase(db *gorm.DB, tenantID uint64, kbID string, row any) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := assertKnowledgeBaseActive(tx, tenantID, kbID); err != nil {
			return err
		}
		return tx.Create(row).Error
	})
}

// Save would fall back to an upsert after a concurrent soft delete.
func (r *knowledgeBaseRepository) UpdateKnowledgeBase(ctx context.Context, kb *types.KnowledgeBase) error {
	res := r.db.WithContext(ctx).Where("tenant_id = ? AND id = ?", kb.TenantID, kb.ID).
		Select("*").Omit("DeletedAt").Updates(kb)
	if res.Error == nil && res.RowsAffected == 0 {
		return ErrKnowledgeBaseNotFound
	}
	return res.Error
}

// UpdateKnowledgeBaseGeneratedProfile writes the generated_profile column
// only. The rest of the row is left untouched so a settings save that lands
// while a profile is being generated is not overwritten by the worker.
func (r *knowledgeBaseRepository) UpdateKnowledgeBaseGeneratedProfile(
	ctx context.Context, id string, profile *types.KnowledgeBaseProfile,
) error {
	if id == "" {
		return errors.New("knowledge base ID cannot be empty")
	}
	var value interface{}
	if profile != nil {
		value = *profile
	}
	return r.db.WithContext(ctx).Model(&types.KnowledgeBase{}).
		Where("id = ?", id).
		Updates(map[string]interface{}{
			"generated_profile": value,
			"updated_at":        time.Now(),
		}).Error
}

// Only the transaction that transitions the KB to deleted may create a cleanup job.
func (r *knowledgeBaseRepository) DeleteKnowledgeBase(ctx context.Context, payload types.KBDeletePayload) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Where("tenant_id = ? AND id = ?", payload.TenantID, payload.KnowledgeBaseID).
			Delete(&types.KnowledgeBase{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrKnowledgeBaseNotFound
		}
		// Cancelled queue entries will never publish a result for these receipts.
		if err := cancelSourceOperations(tx.Where("tenant_id = ? AND kb_id = ?", payload.TenantID, payload.KnowledgeBaseID)); err != nil {
			return err
		}
		return tx.Create(&types.TaskPendingOp{
			TenantID: payload.TenantID, TaskType: types.TypeKBDelete,
			Scope: types.TaskScopeDeletedKB, ScopeID: payload.KnowledgeBaseID,
			Op: "delete", DedupKey: payload.KnowledgeBaseID, Payload: data, EnqueuedAt: time.Now(),
		}).Error
	})
}

// A hidden KB still needs its vector store and embedding model until both
// the KB job and any independently retired vector batches have drained.
// Restrict this exception to dependency checks; normal reads stay scoped.
func pendingVectorCleanup(db *gorm.DB, tenantID uint64) (deleting, retiring *gorm.DB) {
	deleting = db.Model(&types.TaskPendingOp{}).Select("scope_id").
		Where("tenant_id = ? AND task_type = ? AND scope = ?", tenantID, types.TypeKBDelete, types.TaskScopeDeletedKB)
	retiring = db.Model(&SourceCleanup{}).Select("kb_id").
		Where("tenant_id = ? AND kind = 'vectors' AND abandoned_at IS NULL", tenantID)
	return deleting, retiring
}

// CountByVectorStoreID counts tenant KBs that still depend on the store.
//
// Pass db == nil to use the repository's default db handle; pass a *gorm.DB
// bound to a transaction (e.g., from db.Transaction) to share the same
// write-lock context as the caller. Query column order matches the
// composite index idx_knowledge_bases_tenant_vector_store(tenant_id,
// vector_store_id).
func (r *knowledgeBaseRepository) CountByVectorStoreID(
	ctx context.Context, db *gorm.DB, tenantID uint64, storeID string,
) (int64, error) {
	if db == nil {
		db = r.db
	}
	var count int64
	db = db.WithContext(ctx)
	deleting, retiring := pendingVectorCleanup(db, tenantID)
	err := db.Unscoped().Model(&types.KnowledgeBase{}).
		Where("tenant_id = ? AND vector_store_id = ?", tenantID, storeID).
		Where("deleted_at IS NULL OR id IN (?) OR id IN (?)", deleting, retiring).
		Count(&count).Error
	return count, err
}

func knowledgeBasesUsingModel(db *gorm.DB, tenantID uint64, modelID string) *gorm.DB {
	deleting, retiring := pendingVectorCleanup(db, tenantID)
	// Each live document and retired batch records the model used to index it.
	// It may differ from the KB's current setting.
	documents := db.Model(&types.Knowledge{}).Select("knowledge_base_id").
		Where("tenant_id = ? AND embedding_model_id = ?", tenantID, modelID)
	retiring = retiring.Where("model_id = ?", modelID)
	active := scopeKnowledgeBasesByModelID(db.Where("deleted_at IS NULL"), modelID)
	return db.Unscoped().Model(&types.KnowledgeBase{}).Where("tenant_id = ?", tenantID).
		Where(active.Or("embedding_model_id = ? AND id IN (?)", modelID, deleting).
			Or("id IN (?)", documents).Or("id IN (?)", retiring))
}

func (r *knowledgeBaseRepository) CountByModelID(
	ctx context.Context, tenantID uint64, modelID string,
) (int64, error) {
	var count int64
	err := knowledgeBasesUsingModel(r.db.WithContext(ctx), tenantID, modelID).Count(&count).Error
	return count, err
}

// ListModelUsages uses the same dependency checks as CountByModelID.
func (r *knowledgeBaseRepository) ListModelUsages(
	ctx context.Context, tenantID uint64, modelID string,
) ([]types.ModelUsageResource, error) {
	rows := make([]*types.KnowledgeBase, 0)
	query := knowledgeBasesUsingModel(r.db.WithContext(ctx), tenantID, modelID).
		Select(
			"id", "name", "deleted_at", "embedding_model_id", "summary_model_id",
			"image_processing_config", "vlm_config", "asr_config", "wiki_config", "auto_tag_config",
			"question_generation_config", "profile_config",
		)
	if err := query.Order("name ASC, id ASC").Limit(types.ModelUsageListLimit).Find(&rows).Error; err != nil {
		return nil, err
	}

	usages := make([]types.ModelUsageResource, 0, len(rows))
	for _, row := range rows {
		bindings := knowledgeBaseModelUsageBindings(row, modelID)
		if row.DeletedAt.Valid || len(bindings) == 0 {
			bindings = []types.ModelUsageBinding{types.ModelUsageBindingEmbeddingModel}
		}
		usages = append(usages, types.ModelUsageResource{
			ID:       row.ID,
			Name:     row.Name,
			Bindings: bindings,
		})
	}
	return usages, nil
}
