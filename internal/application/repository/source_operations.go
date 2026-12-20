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

func (s *SourceOperations) Start(ctx context.Context, op *SourceOperation) (bool, error) {
	op.UpdatedAt = time.Now().UTC()
	res := s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(op)
	if res.Error != nil || res.RowsAffected == 1 {
		return res.RowsAffected == 1, res.Error
	}
	var previous SourceOperation
	err := s.DB.WithContext(ctx).Where("tenant_id = ? AND kb_id = ? AND knowledge_id = ? AND caller_id = ? AND request_key = ?",
		op.TenantID, op.KBID, op.KnowledgeID, op.CallerID, op.RequestKey).First(&previous).Error
	if err == nil {
		*op = previous
	}
	return false, err
}

func (s *SourceOperations) Get(ctx context.Context, tenant, caller uint64, id string) (*SourceOperation, error) {
	var op SourceOperation
	err := s.DB.WithContext(ctx).Where("tenant_id = ? AND caller_id = ? AND id = ?", tenant, caller, id).First(&op).Error
	return &op, err
}

// Prune deletes source operation idempotency records older than before.
func (s *SourceOperations) Prune(ctx context.Context, before time.Time, limit int) (int64, error) {
	if limit <= 0 {
		limit = 500
	}
	var ids []string
	if err := s.DB.WithContext(ctx).Model(&SourceOperation{}).
		Where("updated_at < ?", before).Order("updated_at").Limit(limit).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := s.DB.WithContext(ctx).Where("id IN ?", ids).Delete(&SourceOperation{})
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
