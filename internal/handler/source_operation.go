package handler

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"knowledge-base-core/internal/application/repository"
	app "knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/types"
)

type operationStoreKey struct{}

func OperationStore(s *repository.SourceOperations) gin.HandlerFunc {
	return func(c *gin.Context) {
		if s != nil {
			c.Request = c.Request.WithContext(context.WithValue(c.Request.Context(), operationStoreKey{}, s))
		}
		c.Next()
	}
}

func beginReplacement(ctx context.Context, k *types.Knowledge, file *multipart.FileHeader, marker, expected string) (*repository.SourceOperation, bool, error) {
	store, _ := ctx.Value(operationStoreKey{}).(*repository.SourceOperations)
	if store == nil {
		return nil, false, app.NewInternalServerError("Operation store unavailable")
	}
	f, err := file.Open()
	if err != nil {
		return nil, false, app.NewBadRequestError("Cannot read upload")
	}
	defer f.Close()
	hash := sha256.New()
	fmt.Fprintf(hash, "%q:%q:", expected, file.Filename)
	legacy := k.GetMetadata()["yhsj_replacement"] == marker
	var writer io.Writer = hash
	// The old implementation persisted only the marker and the document's
	// MD5. Compare the actual uploaded bytes before acknowledging a replay.
	content := md5.New()
	if legacy {
		writer = io.MultiWriter(hash, content)
	}
	if _, err = io.Copy(writer, f); err != nil {
		return nil, false, app.NewBadRequestError("Cannot read upload")
	}
	digest := fmt.Sprintf("%x", hash.Sum(nil))
	key, _ := types.TenantAPIKeyScopeFromContext(ctx)
	op := &repository.SourceOperation{ID: uuid.NewString(), TenantID: k.TenantID, KBID: k.KnowledgeBaseID, KnowledgeID: k.ID, CallerID: key.KeyID, RequestKey: marker, Digest: digest, Status: "accepted"}
	if legacy {
		if file.Filename != k.FileName || fmt.Sprintf("%x", content.Sum(nil)) != k.FileHash {
			return nil, false, app.NewConflictError("Historical replacement does not match the published file")
		}
		op.Status = "published"
	}
	created, err := store.Start(ctx, op)
	if errors.Is(err, repository.ErrKnowledgeBaseNotFound) {
		return nil, false, app.NewNotFoundError("Knowledge base not found")
	}
	if errors.Is(err, repository.ErrKnowledgeNotFound) {
		return nil, false, app.NewNotFoundError("Knowledge not found")
	}
	if err != nil {
		return nil, false, app.NewInternalServerError("Cannot reserve operation")
	}
	if op.Digest != digest {
		return nil, false, app.NewConflictError("Replacement identifier already used with different input")
	}
	return op, created && op.Status == "accepted", nil
}

func (h *KnowledgeHandler) GetSourceOperation(c *gin.Context) {
	ctx := c.Request.Context()
	store, _ := ctx.Value(operationStoreKey{}).(*repository.SourceOperations)
	tenant, ok := types.TenantIDFromContext(ctx)
	key, _ := types.TenantAPIKeyScopeFromContext(ctx)
	if store == nil || !ok {
		_ = c.Error(app.NewInternalServerError("Operation store unavailable"))
		return
	}
	op, err := store.Get(ctx, tenant, key.KeyID, c.Param("id"))
	if err != nil || types.AuthorizeTenantAPIKeyKnowledgeBases(ctx, op.KBID) != nil {
		_ = c.Error(app.NewNotFoundError("Operation not found"))
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": op})
}
