package handler

import (
	"context"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"knowledge-base-core/internal/application/repository"
	apperrors "knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/types"
)

// Inspect a bounded page of live documents. Unknown external stores are
// reported explicitly, not counted as absent vectors.
func (h *KnowledgeBaseHandler) Consistency(c *gin.Context) {
	kb, _, owner, _, err := h.validateAndGetKnowledgeBase(c)
	if err != nil {
		_ = c.Error(err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
	defer cancel()
	tenant, ok := types.TenantIDFromContext(ctx)
	if !ok || kb == nil || tenant != owner || kb.TenantID != tenant {
		_ = c.Error(apperrors.NewForbiddenError("Knowledge base owner required"))
		return
	}
	store, _ := ctx.Value(operationStoreKey{}).(*repository.SourceOperations)
	if store == nil {
		_ = c.Error(apperrors.NewInternalServerError("Operation store unavailable"))
		return
	}
	db := store.DB.WithContext(ctx)
	var docs []types.Knowledge
	q := db.Where("tenant_id = ? AND knowledge_base_id = ?", owner, kb.ID)
	if after := c.Query("after"); after != "" {
		q = q.Where("id > ?", after)
	}
	if err := q.Order("id").Limit(26).Find(&docs).Error; err != nil {
		_ = c.Error(apperrors.NewInternalServerError("Cannot inspect documents"))
		return
	}
	next := ""
	if len(docs) > 25 {
		docs = docs[:25]
		next = docs[24].ID
	}
	table := "embeddings"
	if db.Name() == "sqlite" {
		table = "lite_embeddings"
	}
	local := (kb.VectorStoreID == nil || *kb.VectorStoreID == "") && db.Migrator().HasTable(table)
	items := make([]gin.H, 0, len(docs))
	for _, k := range docs {
		row := gin.H{"knowledge_id": k.ID, "file_hash": k.FileHash, "status": k.ParseStatus, "storage_bytes": k.StorageSize,
			"file": "not_applicable", "vectors": "unchecked"}
		var count int64
		if err := db.Model(&types.Chunk{}).Where("tenant_id = ? AND knowledge_id = ?", owner, k.ID).Count(&count).Error; err != nil {
			_ = c.Error(apperrors.NewInternalServerError("Cannot inspect chunks"))
			return
		}
		row["chunks"] = count
		if k.FilePath != "" {
			row["file"] = "unchecked"
			if h.knowledgeService != nil {
				f, _, err := h.knowledgeService.GetKnowledgeFile(ctx, k.ID)
				if err != nil || f == nil {
					row["file"] = "unreadable"
				} else {
					// Object stores can defer the request until the first read.
					var first [1]byte
					_, readErr := io.ReadFull(f, first[:])
					_ = f.Close()
					if readErr == nil || (readErr == io.EOF && k.FileSize == 0) {
						row["file"] = "readable"
					} else {
						row["file"] = "unreadable"
					}
				}
			}
		}
		if local && kb.NeedsEmbeddingModel() {
			var n int64
			if err := db.Table(table).Where("knowledge_base_id = ? AND knowledge_id = ?", kb.ID, k.ID).Count(&n).Error; err == nil {
				row["vectors"] = n
				if n == 0 && count > 0 && k.StorageSize > 0 {
					row["index_mismatch"] = true
				}
			}
		}
		if count == 0 && k.StorageSize > 0 {
			row["storage_mismatch"] = true
		}
		items = append(items, row)
	}
	var used, computed int64
	if err := db.Model(&types.Tenant{}).Select("storage_used").Where("id = ?", owner).Row().Scan(&used); err != nil {
		_ = c.Error(apperrors.NewInternalServerError("Cannot read storage usage"))
		return
	}
	if err := db.Model(&types.Knowledge{}).Select("COALESCE(SUM(storage_size),0)").Where("tenant_id = ?", owner).Row().Scan(&computed); err != nil {
		_ = c.Error(apperrors.NewInternalServerError("Cannot calculate storage usage"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"tenant_id": owner, "knowledge_base_id": kb.ID,
		"documents": items, "next_after": next, "tenant_storage_mismatch": used != computed}})
}
