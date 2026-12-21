package repository

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"knowledge-base-core/internal/types"
)

type SourceCleanup struct {
	ID          string
	TenantID    uint64
	KBID        string `gorm:"column:kb_id"`
	KnowledgeID string
	Kind        string
	Resource    string
	ModelID     string
	Attempts    int
	RetryAt     time.Time
	AbandonedAt *time.Time
}

func (SourceCleanup) TableName() string { return "source_cleanup" }

// Once a standalone deletion commits, a retry cannot find the document in
// the live list. Keep its file snapshot in the same transaction as the row.
func planDeletedFiles(tx *gorm.DB, tenantID uint64, docs []types.Knowledge, files map[string][]string) error {
	jobs := make([]SourceCleanup, 0, len(docs))
	for _, doc := range docs {
		data, err := json.Marshal(files[doc.ID])
		if err != nil {
			return err
		}
		jobs = append(jobs, SourceCleanup{
			ID: uuid.NewString(), TenantID: tenantID, KBID: doc.KnowledgeBaseID, KnowledgeID: doc.ID,
			Kind: "document_files", Resource: string(data), RetryAt: time.Now().UTC(),
		})
	}
	return tx.CreateInBatches(jobs, 100).Error
}

func planRetirement(tx *gorm.DB, k *types.Knowledge, values map[string]interface{}, retired []string) error {
	add := func(kind, resource string) error {
		return tx.Create(&SourceCleanup{ID: uuid.NewString(), TenantID: k.TenantID, KBID: k.KnowledgeBaseID,
			KnowledgeID: k.ID, Kind: kind, Resource: resource, ModelID: k.EmbeddingModelID, RetryAt: time.Now().UTC().Add(time.Minute)}).Error
	}
	if path, ok := values["file_path"].(string); ok && path != k.FilePath && k.FilePath != "" {
		if err := add("file", k.FilePath); err != nil {
			return err
		}
	}
	if k.EmbeddingModelID != "" {
		for batch := range slices.Chunk(retired, 500) {
			data, err := json.Marshal(batch)
			if err != nil {
				return err
			}
			if err := add("vectors", string(data)); err != nil {
				return err
			}
		}
	}
	return nil
}

type SourceOperation struct {
	ID          string    `json:"operation_id"`
	TenantID    uint64    `json:"-"`
	KBID        string    `json:"knowledge_base_id" gorm:"column:kb_id"`
	KnowledgeID string    `json:"knowledge_id"`
	CallerID    uint64    `json:"-"`
	RequestKey  string    `json:"-"`
	Digest      string    `json:"-"`
	Status      string    `json:"status"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type SourceOperations struct{ DB *gorm.DB }

func NewSourceOperations(db *gorm.DB) *SourceOperations { return &SourceOperations{DB: db} }

func (s *SourceOperations) RetireFiles(ctx context.Context, tenantID uint64, kbID, knowledgeID string, refs []string) error {
	jobs := make([]SourceCleanup, 0, len(refs))
	for _, ref := range refs {
		jobs = append(jobs, SourceCleanup{
			ID: uuid.NewString(), TenantID: tenantID, KBID: kbID, KnowledgeID: knowledgeID,
			Kind: "file", Resource: ref, RetryAt: time.Now().UTC(),
		})
	}
	return s.DB.WithContext(ctx).CreateInBatches(jobs, 100).Error
}

func (s *SourceOperations) RetireVectors(ctx context.Context, kb *types.KnowledgeBase, knowledgeID string, ids []string) error {
	return planRetirement(s.DB.WithContext(ctx), &types.Knowledge{
		ID: knowledgeID, TenantID: kb.TenantID, KnowledgeBaseID: kb.ID, EmbeddingModelID: kb.EmbeddingModelID,
	}, nil, ids)
}

func (s *SourceOperations) Start(ctx context.Context, op *SourceOperation) (bool, error) {
	op.UpdatedAt = time.Now().UTC()
	var created bool
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialize new receipts with cancellation in DeleteKnowledgeBase.
		if err := assertKnowledgeActive(tx, op.TenantID, op.KBID, op.KnowledgeID); err != nil {
			return err
		}
		res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(op)
		created = res.RowsAffected == 1
		return res.Error
	})
	if err != nil || created {
		return created && err == nil, err
	}
	var previous SourceOperation
	err = s.DB.WithContext(ctx).Where("tenant_id = ? AND kb_id = ? AND knowledge_id = ? AND caller_id = ? AND request_key = ?",
		op.TenantID, op.KBID, op.KnowledgeID, op.CallerID, op.RequestKey).First(&previous).Error
	if err == nil {
		*op = previous
	}
	return false, err
}

func cancelSourceOperations(scope *gorm.DB) error {
	return scope.Model(&SourceOperation{}).Where("status IN ?", []string{"accepted", "processing"}).
		Updates(map[string]any{"status": "cancelled", "updated_at": time.Now().UTC()}).Error
}

func (s *SourceOperations) Get(ctx context.Context, tenant, caller uint64, id string) (*SourceOperation, error) {
	var op SourceOperation
	err := s.DB.WithContext(ctx).Where("tenant_id = ? AND caller_id = ? AND id = ?", tenant, caller, id).First(&op).Error
	return &op, err
}

// Prune only expires completed receipts. An in-flight operation still owns its key.
func (s *SourceOperations) Prune(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit <= 0 {
		limit = 500
	}
	var ids []string
	terminal := []string{"published", "failed", "cancelled"}
	if err := s.DB.WithContext(ctx).Model(&SourceOperation{}).
		Where("status IN ? AND updated_at < ?", terminal, before).Order("updated_at").Limit(limit).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.DB.WithContext(ctx).Where("id IN ? AND status IN ? AND updated_at < ?", ids, terminal, before).
		Delete(&SourceOperation{})
	return res.RowsAffected, res.Error
}

func (s *SourceOperations) Finish(ctx context.Context, id string, status string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	return s.DB.WithContext(ctx).Model(&SourceOperation{}).Where("id = ? AND status = ?", id, "accepted").
		Updates(map[string]interface{}{"status": status, "updated_at": time.Now().UTC()}).Error
}

// The SQL publication and the externally visible operation result must agree.
func updateSourceOperation(tx *gorm.DB, k *types.Knowledge, values map[string]interface{}) error {
	token := k.GetMetadata()["_pending_source_version"]
	if token == "" {
		return nil
	}
	status, _ := values["parse_status"].(string)
	if _, published := values["file_path"]; published {
		status = "published"
	} else if status != "processing" && status != "failed" && status != "cancelled" {
		return nil
	}
	return tx.Model(&SourceOperation{}).Where("tenant_id = ? AND knowledge_id = ? AND id = ? AND status IN ?", k.TenantID, k.ID, token, []string{"accepted", "processing"}).
		Updates(map[string]interface{}{"status": status, "updated_at": time.Now().UTC()}).Error
}
