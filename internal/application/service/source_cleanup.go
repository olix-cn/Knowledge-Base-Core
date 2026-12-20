package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/application/service/retriever"
	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

const (
	sourceCleanupMaxAttempts  = 12
	sourceOperationRetention  = 30 * 24 * time.Hour
	sourceOperationPruneBatch = 500
)

type retirementStore interface {
	RetirementStore() *repository.SourceOperations
}

// PruneSourceOperations removes idempotency receipts past their retention.
func PruneSourceOperations(ctx context.Context, store *repository.SourceOperations) {
	if store == nil {
		return
	}
	cutoff := time.Now().UTC().Add(-sourceOperationRetention)
	removed, err := store.Prune(ctx, cutoff, sourceOperationPruneBatch)
	if err != nil {
		logger.Warnf(ctx, "Prune source operations: %v", err)
		return
	}
	if removed > 0 {
		logger.Infof(ctx, "Pruned %d expired source operation(s)", removed)
	}
}

func (s *knowledgeService) drainDocumentCleanup(ctx context.Context, k *types.Knowledge) {
	if store, ok := s.repo.(retirementStore); ok {
		s.drainRetired(ctx, store.RetirementStore(), k)
	}
}

func RunSourceCleanup(ctx context.Context, svc interfaces.KnowledgeService, store *repository.SourceOperations) {
	if s, ok := svc.(*knowledgeService); ok {
		s.drainRetired(ctx, store, nil)
	}
}

func (s *knowledgeService) drainRetired(ctx context.Context, store *repository.SourceOperations, k *types.Knowledge) {
	now := time.Now().UTC()
	q := store.DB.WithContext(ctx).Model(&repository.SourceCleanup{}).
		Where("abandoned_at IS NULL")
	if k != nil {
		q = q.Where("tenant_id = ? AND knowledge_id = ? AND attempts = 0", k.TenantID, k.ID)
	} else {
		q = q.Where("retry_at <= ?", now)
	}
	var jobs []repository.SourceCleanup
	if err := q.Order("retry_at, id").Limit(32).Find(&jobs).Error; err != nil {
		logger.Warnf(ctx, "Read source cleanup queue: %v", err)
		return
	}
	for _, job := range jobs {
		if ctx.Err() != nil {
			return
		}
		db := store.DB.WithContext(ctx)
		attempt := job.Attempts + 1
		res := db.Model(&repository.SourceCleanup{}).Where("id = ? AND attempts = ?", job.ID, job.Attempts).
			Updates(map[string]any{"attempts": attempt, "retry_at": time.Now().UTC().Add(time.Minute << min(attempt, 6))})
		if res.Error != nil || res.RowsAffected != 1 {
			continue
		}
		call, cancel := context.WithTimeout(ctx, 20*time.Second)
		started := time.Now()
		err := s.removeRetired(call, store, job)
		types.ObserveStage("source_cleanup", started, err != nil)
		cancel()
		if err != nil {
			logger.Warnf(ctx, "Source cleanup %s attempt %d: %v", job.ID, attempt, err)
			if attempt >= sourceCleanupMaxAttempts {
				abandonedAt := time.Now().UTC()
				if markErr := db.Model(&repository.SourceCleanup{}).
					Where("id = ? AND attempts = ?", job.ID, attempt).
					Update("abandoned_at", abandonedAt).Error; markErr != nil {
					logger.Warnf(ctx, "Mark cleanup %s abandoned: %v", job.ID, markErr)
				} else {
					logger.Errorf(ctx, "Source cleanup %s abandoned after %d attempts: %v", job.ID, attempt, err)
				}
			}
			continue
		}
		if err := db.Where("id = ? AND attempts = ?", job.ID, attempt).Delete(&repository.SourceCleanup{}).Error; err != nil {
			logger.Warnf(ctx, "Acknowledge cleanup %s: %v", job.ID, err)
		}
	}
}

func (s *knowledgeService) removeRetired(ctx context.Context, store *repository.SourceOperations, job repository.SourceCleanup) error {
	ctx = types.WithExecutionTenant(ctx, job.TenantID)
	tenant, err := s.tenantRepo.GetTenantByID(ctx, job.TenantID)
	if err != nil {
		return err
	}
	ctx = context.WithValue(ctx, types.TenantInfoContextKey, tenant)
	kb, err := s.kbService.GetKnowledgeBaseByID(ctx, job.KBID)
	if err != nil {
		return err
	}
	if kb == nil || kb.TenantID != job.TenantID {
		return errors.New("cannot verify knowledge base")
	}
	var refs int64
	db := store.DB.WithContext(ctx)
	switch job.Kind {
	case "file":
		if err := db.Model(&types.Knowledge{}).Where("file_path = ?", job.Resource).Count(&refs).Error; err != nil {
			return err
		}
		if refs != 0 {
			return errors.New("source still in use")
		}
		err = s.resolveFileServiceForPath(ctx, kb, job.Resource).DeleteFile(ctx, job.Resource)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	case "vectors":
		var ids []string
		if err := json.Unmarshal([]byte(job.Resource), &ids); err != nil {
			return err
		}
		if len(ids) == 0 {
			return errors.New("no chunk IDs")
		}
		if err := db.Model(&types.Chunk{}).Where("id IN ?", ids).Count(&refs).Error; err != nil {
			return err
		}
		if refs != 0 {
			return errors.New("chunks still in use")
		}
		model, err := s.modelService.GetEmbeddingModel(ctx, job.ModelID)
		if err != nil {
			return err
		}
		engine, err := retriever.CreateRetrieveEngineForKB(ctx, s.retrieveEngine, s.ownership, job.TenantID, kb.VectorStoreID)
		if err != nil {
			return err
		}
		return engine.DeleteByChunkIDList(ctx, ids, model.GetDimensions(), kb.Type)
	}
	return fmt.Errorf("unknown retirement kind %q", job.Kind)
}
