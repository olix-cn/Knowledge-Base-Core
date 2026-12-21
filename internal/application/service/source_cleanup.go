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

// A parse can finish uploading after the KB worker has taken its last file
// snapshot. Check the owner after binding: a later KB deletion will see the
// bindings, an earlier one needs independent, retryable cleanup.
func (s *knowledgeService) retireLateBindings(ctx context.Context, tenantID uint64, knowledgeID string, refs []string) {
	store, ok := s.repo.(retirementStore)
	if !ok || len(refs) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	ops := store.RetirementStore()
	var kbID string
	err := ops.DB.WithContext(ctx).Table("knowledges AS k").Select("k.knowledge_base_id").
		Joins("JOIN knowledge_bases AS kb ON kb.id = k.knowledge_base_id AND kb.tenant_id = k.tenant_id").
		Where("k.tenant_id = ? AND k.id = ?", tenantID, knowledgeID).
		Where("k.deleted_at IS NOT NULL OR kb.deleted_at IS NOT NULL").Scan(&kbID).Error
	if err != nil {
		logger.Warnf(ctx, "Check resource owner %s after binding: %v", knowledgeID, err)
		return
	}
	if kbID == "" {
		return
	}
	if err := ops.RetireFiles(ctx, tenantID, kbID, knowledgeID, uniqueNonEmptyStrings(refs)); err != nil {
		logger.Errorf(ctx, "Queue late resource cleanup for knowledge %s: %v", knowledgeID, err)
	}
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
		job.Attempts = attempt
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
	// Retired versions outlive the KB. Read its storage bindings for cleanup
	// only, retaining the tenant fence even when the KB is soft-deleted.
	db := store.DB.WithContext(ctx)
	var kb types.KnowledgeBase
	if err := db.Unscoped().Where("tenant_id = ? AND id = ?", job.TenantID, job.KBID).First(&kb).Error; err != nil {
		return err
	}
	kb.EnsureDefaults()
	var refs int64
	switch job.Kind {
	case "document_files":
		var snapshot []string
		if err := json.Unmarshal([]byte(job.Resource), &snapshot); err != nil {
			return err
		}
		// A parser may have bound more images between the original scan and
		// the soft delete. Bindings after this point have their own cleanup.
		paths, err := includeBoundFiles(ctx, s.resourceCatalog, job.KnowledgeID, snapshot)
		if err != nil {
			return err
		}
		if len(paths) > len(snapshot) {
			data, err := json.Marshal(paths)
			if err != nil {
				return err
			}
			res := db.Model(&job).Where("attempts = ?", job.Attempts).Update("resource", string(data))
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return errors.New("document cleanup claim lost")
			}
		}
		cleanup := knowledgeFileCleanup{tenantID: job.TenantID, catalog: s.resourceCatalog, tenants: s.tenantRepo, resolver: s.storageResolver}
		for _, path := range paths {
			if err := cleanup.remove(ctx, s.fileSvc, job.KnowledgeID, path); err != nil {
				return err
			}
		}
		return nil
	case "file":
		if err := db.Model(&types.Knowledge{}).Where("file_path = ?", job.Resource).Count(&refs).Error; err != nil {
			return err
		}
		if refs != 0 {
			return errors.New("source still in use")
		}
		owner := knowledgeResourceOwners(s.resourceCatalog, job.KnowledgeID)
		_, deletable, err := owner.releaseFile(ctx, job.TenantID, job.Resource)
		if err != nil || !deletable {
			return err
		}
		err = s.resolveFileServiceForPath(ctx, &kb, job.Resource).DeleteFile(ctx, job.Resource)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, errResourceNotFound) {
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
