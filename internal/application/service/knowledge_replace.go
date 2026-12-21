package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/application/service/retriever"
	werrors "knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/models/embedding"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
	secutils "knowledge-base-core/internal/utils"
)

const replacementTokenKey = "_pending_source_version"

// ReplaceKnowledgeFile reserves a version without changing the visible source.
func (s *knowledgeService) ReplaceKnowledgeFile(ctx context.Context,
	knowledgeID string, file *multipart.FileHeader, customFileName string, metadata map[string]string,
	expectedHash ...string,
) (*types.Knowledge, error) {
	if file == nil {
		return nil, werrors.NewBadRequestError("file is required")
	}
	existing, kb, err := loadKnowledgeWrite(ctx, s.repo, s.kbService, knowledgeID)
	if err != nil {
		return nil, err
	}
	if kb != nil && kb.Type == types.KnowledgeBaseTypeFAQ {
		return nil, werrors.NewBadRequestError("FAQ 知识库不支持文件上传，请使用 FAQ 导入功能")
	}
	if existing.Type != "file" || existing.FilePath == "" {
		return nil, werrors.NewBadRequestError("only file knowledge can have its file replaced")
	}
	if existing.ParseStatus == types.ParseStatusDeleting {
		return nil, werrors.NewBadRequestError("knowledge is being deleted")
	}
	if len(expectedHash) > 0 && existing.FileHash != expectedHash[0] {
		return nil, werrors.NewConflictError("The original file has changed")
	}
	if isInFlightParseStatus(existing.ParseStatus) {
		return nil, werrors.NewConflictError("A parse is already in progress")
	}
	if err := s.checkStorageEngineConfigured(ctx, kb); err != nil {
		return nil, err
	}

	fileName, folderPath := file.Filename, existing.FolderPath
	if customFileName != "" {
		customFolder, customName := types.SplitKnowledgeRelativePath(customFileName)
		if customName == "" {
			customName = file.Filename
		}
		fileName = customName
		// A path-qualified name relocates the knowledge. A bare filename
		// keeps the existing folder so callers can pass file.Filename as
		// customFileName without moving the document to the KB root.
		if knowledgeCustomNameRelocates(customFileName) {
			folderPath = customFolder
		}
	}
	safeFileName, ok := secutils.ValidateInput(fileName)
	if !ok {
		return nil, werrors.NewValidationError("文件名包含非法字符")
	}
	if folderPath != "" {
		safeFolderPath, ok := secutils.ValidateInput(folderPath)
		if !ok {
			return nil, werrors.NewValidationError("文件夹路径包含非法字符")
		}
		folderPath = types.NormalizeKnowledgeFolderPath(safeFolderPath)
	}
	fileType := getFileType(safeFileName)

	// Validate stored overrides against the candidate file type.
	overrides, err := existing.ProcessOverrides()
	if err != nil {
		return nil, err
	}
	if _, err := resolveFileImportProcessConfig(ctx, kb, fileType, overrides, nil); err != nil {
		return nil, err
	}

	if err := ValidateJSONUploadContent(safeFileName, file); err != nil {
		logger.Errorf(ctx, "Invalid JSON replacement content for knowledge %s: %v", existing.ID, err)
		return nil, err
	}

	hash, err := calculateFileHash(file)
	if err != nil {
		return nil, err
	}
	baseMetadata, err := withoutReplacementToken(existing.Metadata)
	if err != nil {
		return nil, err
	}
	newMetadata, err := mergeKnowledgeMetadata(baseMetadata, metadata)
	if err != nil {
		return nil, err
	}

	if hash == existing.FileHash && safeFileName == existing.FileName && folderPath == existing.FolderPath {
		current := existing.GetMetadata()
		for k, v := range metadata {
			if current[k] != v {
				updated, err := s.repo.UpdateSourceVersion(ctx, existing, map[string]interface{}{"metadata": newMetadata})
				if err != nil {
					return nil, err
				}
				if !updated {
					return nil, werrors.NewConflictError("The original file has changed")
				}
				existing.Metadata = newMetadata
				break
			}
		}
		return existing, types.NewDuplicateFileError(existing)
	}

	candidate := *existing
	// The legacy marker describes the previous file, not its successor.
	if existing.GetMetadata()["yhsj_replacement"] != "" {
		fields, err := newMetadata.Map()
		if err != nil {
			return nil, err
		}
		delete(fields, "yhsj_replacement")
		newMetadata, err = json.Marshal(fields)
		if err != nil {
			return nil, err
		}
	}
	candidate.FileName, candidate.FileType = safeFileName, fileType
	eff := ResolveProcessConfig(kb, overrides)
	if err := s.preflightReparseEngine(ctx, &candidate, eff); err != nil {
		return nil, err
	}
	token := uuid.New().String()
	if id, ok := types.SourceOperationID(ctx); ok {
		token = id
	}
	reserved, err := mergeKnowledgeMetadata(existing.Metadata, map[string]string{replacementTokenKey: token})
	if err != nil {
		return nil, err
	}
	fileSvc := s.resolveFileService(ctx, kb)
	newPath, err := fileSvc.SaveFile(ctx, file, existing.TenantID, existing.ID)
	if err != nil {
		logger.Errorf(ctx, "Failed to save replacement file for knowledge %s: %v", existing.ID, err)
		return nil, err
	}
	// Compensations must still run if the caller's context is cancelled
	// mid-replacement (e.g. a sync task hitting its timeout).
	cleanupCtx := context.WithoutCancel(ctx)

	title := existing.Title
	if title == existing.FileName {
		title = safeFileName
	}
	replacement := &types.DocumentReplacement{
		Token: token, OriginalPath: existing.FilePath, OriginalHash: existing.FileHash,
		Hash: hash, Size: file.Size, Title: title, Folder: folderPath, Metadata: newMetadata,
	}
	payload := types.DocumentProcessPayload{
		TenantID: existing.TenantID, KnowledgeID: existing.ID, KnowledgeBaseID: existing.KnowledgeBaseID,
		FilePath: newPath, FileName: safeFileName, FileType: fileType, Replacement: replacement,
		EnableMultimodel: eff.EnableMultimodel, EnableQuestionGeneration: eff.QuestionGenerationConfig.Enabled,
		QuestionCount: eff.QuestionGenerationConfig.QuestionCount, Language: types.LanguageFromContextOrDefault(ctx),
	}
	if payload.QuestionCount <= 0 {
		payload.QuestionCount = 3
	}
	body, err := json.Marshal(payload)
	if err != nil {
		s.discardUnpublishedSource(cleanupCtx, fileSvc, existing, newPath)
		return nil, err
	}
	updated, err := s.repo.UpdateSourceVersion(ctx, existing, map[string]interface{}{
		"metadata": reserved, "parse_status": types.ParseStatusPending, "error_message": "", "updated_at": time.Now(),
	})
	if err != nil || !updated {
		current, readErr := s.repo.GetKnowledgeByID(cleanupCtx, existing.TenantID, existing.ID)
		if errors.Is(readErr, repository.ErrKnowledgeNotFound) {
			// The upload can finish after the KB worker took its file snapshot.
			s.discardUnpublishedSource(cleanupCtx, fileSvc, existing, newPath)
			return nil, readErr
		}
		if readErr != nil {
			return nil, readErr
		}
		if current == nil || current.GetMetadata()[replacementTokenKey] != token {
			s.discardUnpublishedSource(cleanupCtx, fileSvc, existing, newPath)
			if err == nil {
				err = werrors.NewConflictError("The original file has changed")
			}
			return nil, err
		}
	}
	task := asynq.NewTask(types.TypeDocumentProcess, body, documentProcessTaskOptions(s.config, asynq.MaxRetry(3))...)
	if _, err := s.task.Enqueue(task); err != nil {
		current, readErr := s.repo.GetKnowledgeByID(cleanupCtx, existing.TenantID, existing.ID)
		if readErr == nil && current != nil && current.ParseStatus == types.ParseStatusPending &&
			current.GetMetadata()[replacementTokenKey] == token {
			if restored, restoreErr := s.repo.UpdateSourceVersion(cleanupCtx, current, map[string]interface{}{
				"metadata": baseMetadata, "parse_status": existing.ParseStatus, "error_message": existing.ErrorMessage,
			}); restoreErr == nil && restored {
				s.discardUnpublishedSource(cleanupCtx, fileSvc, existing, newPath)
			}
		}
		return nil, err
	}
	existing.ParseStatus, existing.ErrorMessage = types.ParseStatusPending, ""
	recordKBActivity(ctx, s.audit, existing.TenantID, existing.KnowledgeBaseID, types.AuditActionKnowledgeUpdated,
		"knowledge", existing.ID, types.AuditOutcomeAccepted, map[string]any{
			"title": title, "source_type": "file", "file_type": fileType,
			"processing_status": "pending", "trigger": kbActivityTrigger(ctx),
		})
	return existing, nil
}

func withoutReplacementToken(raw types.JSON) (types.JSON, error) {
	if len(raw) == 0 {
		return types.JSON("{}"), nil
	}
	values, err := raw.Map()
	if err != nil {
		return nil, err
	}
	delete(values, replacementTokenKey)
	return json.Marshal(values)
}

func ownsReplacement(k *types.Knowledge, v *types.DocumentReplacement) bool {
	return k != nil && v != nil && v.Token != "" && k.FilePath == v.OriginalPath &&
		k.FileHash == v.OriginalHash && k.GetMetadata()[replacementTokenKey] == v.Token
}

func (s *knowledgeService) finishFailedReplacement(ctx context.Context, kb *types.KnowledgeBase, p *types.DocumentProcessPayload, cause error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	current, err := s.repo.GetKnowledgeByID(ctx, p.TenantID, p.KnowledgeID)
	if err != nil || !ownsReplacement(current, p.Replacement) || current.ParseStatus == types.ParseStatusDeleting {
		return
	}
	meta, err := withoutReplacementToken(current.Metadata)
	if err != nil {
		logger.Errorf(ctx, "Cannot clear replacement token: %v", err)
		return
	}
	values := map[string]interface{}{"metadata": meta}
	if current.ParseStatus == types.ParseStatusCancelled {
		// Cancellation already closed the operation. Restore visibility of the
		// last published document only after the candidate worker has stopped.
		if current.EnableStatus == "enabled" && current.ProcessedAt != nil {
			values["parse_status"] = types.ParseStatusCompleted
			values["error_message"] = ""
		}
	} else {
		msg := current.ErrorMessage
		if cause != nil {
			msg = cause.Error()
		}
		if msg == "" {
			msg = "Replacement failed; previous source retained"
		}
		values["parse_status"], values["error_message"] = types.ParseStatusFailed, msg
	}
	if ok, err := s.repo.UpdateSourceVersion(ctx, current, values); err != nil || !ok {
		logger.Warnf(ctx, "Failed to release replacement of %s: %v", current.ID, err)
		return
	}
	s.discardUnpublishedSource(ctx, s.resolveFileServiceForPath(ctx, kb, p.FilePath), current, p.FilePath)
}

// Index rows use fresh IDs. Until the SQL commit they have no readable
// chunks; cleanup must never delete by knowledge ID across both generations.
func (s *knowledgeService) publishReplacement(ctx context.Context, kb *types.KnowledgeBase, k *types.Knowledge,
	p *types.DocumentProcessPayload, added, text []*types.Chunk, model embedding.Embedder,
	engine *retriever.CompositeRetrieveEngine, obsoleteImages []string, multimedia bool,
) error {
	v := p.Replacement
	if len(text) == 0 && !multimedia {
		return fmt.Errorf("replacement contains no readable content")
	}
	oldChunks, err := s.chunkRepo.ListAllChunksByKnowledgeID(ctx, k.TenantID, k.ID)
	if err != nil {
		return err
	}
	retired := make([]string, 0, len(oldChunks))
	for _, c := range oldChunks {
		retired = append(retired, c.ID)
	}
	next := *k
	next.Title, next.FolderPath, next.Metadata = v.Title, v.Folder, v.Metadata
	next.FileName, next.FilePath, next.FileType = p.FileName, p.FilePath, p.FileType
	next.FileHash, next.FileSize = v.Hash, v.Size
	next.Description, next.EmbeddingModelID = "", kb.EmbeddingModelID
	next.PendingSubtasksCount = 0
	if model != nil && engine == nil {
		return fmt.Errorf("replacement index unavailable")
	}
	s.beginStage(ctx, k.ID, types.StageChunking, types.JSONMap{"chunks_planned": len(added)})
	s.endStage(ctx, k.ID, types.StageChunking, types.JSONMap{"chunks_written": len(added)})
	var size int64
	var staged []string
	defer func() {
		if len(staged) > 0 {
			s.removeVersionVectors(ctx, engine, model, kb, k.ID, staged)
		}
	}()
	if model != nil {
		s.beginStage(ctx, k.ID, types.StageEmbedding, types.JSONMap{"chunks_to_embed": len(text)})
		for batch := range slices.Chunk(text, 200) {
			infos := make([]*types.IndexInfo, 0, len(batch))
			for _, c := range batch {
				staged = append(staged, c.ID)
				infos = append(infos, &types.IndexInfo{
					Content:  buildKnowledgeIndexContent(&next, c.EmbeddingContent()),
					SourceID: c.ID, SourceType: types.ChunkSourceType, ChunkID: c.ID,
					KnowledgeID: k.ID, KnowledgeBaseID: kb.ID, IsEnabled: true,
				})
			}
			size += engine.EstimateStorageSize(ctx, model, infos)
			if err := engine.BatchIndex(ctx, model, infos); err != nil {
				return fmt.Errorf("index replacement: %w", err)
			}
		}
	}
	current, err := s.repo.GetKnowledgeByID(ctx, k.TenantID, k.ID)
	if err != nil {
		return err
	}
	if s.currentAttemptSuperseded(ctx, k.ID) {
		// A newer delivery owns the candidate and its cleanup.
		p.Replacement = nil
		return fmt.Errorf("replacement superseded: %w", asynq.SkipRetry)
	}
	if !ownsReplacement(current, v) || current.ParseStatus != types.ParseStatusProcessing {
		return fmt.Errorf("replacement superseded: %w", asynq.SkipRetry)
	}
	finalizeIndexedKnowledgeState(&next, size, len(text), multimedia, time.Now())
	values := map[string]interface{}{
		"title": next.Title, "file_name": next.FileName, "file_path": next.FilePath, "file_type": next.FileType,
		"file_hash": next.FileHash, "file_size": next.FileSize, "metadata": next.Metadata, "folder_path": next.FolderPath,
		"description": "", "processed_at": next.ProcessedAt, "parse_status": next.ParseStatus,
		"summary_status": next.SummaryStatus, "enable_status": next.EnableStatus, "embedding_model_id": next.EmbeddingModelID,
		"pending_subtasks_count": 0, "error_message": "", "updated_at": next.UpdatedAt,
	}
	if err := s.repo.PublishChunks(ctx, current, values, added, retired, size); err != nil {
		if errors.Is(err, repository.ErrKnowledgeBaseNotFound) {
			return err // Publication was rejected; the staged vectors must be removed.
		}
		// A dropped connection at commit leaves the outcome unknown.
		row, readErr := s.repo.GetKnowledgeByID(context.WithoutCancel(ctx), k.TenantID, k.ID)
		if errors.Is(readErr, repository.ErrKnowledgeNotFound) {
			return err
		}
		if readErr != nil || row == nil {
			staged = nil
			return err
		}
		if row.FilePath != p.FilePath {
			return err
		}
	}
	staged = nil
	*k = next
	p.Replacement = nil
	s.prepareWikiForReparse(ctx, k)
	if model != nil {
		s.endStage(ctx, k.ID, types.StageEmbedding, types.JSONMap{"vectors_written": len(text), "storage_bytes": size})
	} else {
		s.skipStage(ctx, k.ID, types.StageEmbedding, "skipped")
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	s.drainDocumentCleanup(cleanup, k)
	if len(obsoleteImages) > 0 {
		deleteExtractedImages(cleanup, s.resolveFileService(cleanup, kb), knowledgeResourceOwners(s.resourceCatalog, k.ID), obsoleteImages)
	}
	if tableSummaryEnabled(kb, k) {
		enqueueDataTableSummaryIfNeeded(ctx, s.task, k.TenantID, k.ID, k.FileName, k.FileType, kb.SummaryModelID, kb.EmbeddingModelID)
	}
	return nil
}

func (s *knowledgeService) removeVersionVectors(
	ctx context.Context, engine *retriever.CompositeRetrieveEngine, model embedding.Embedder,
	kb *types.KnowledgeBase, knowledgeID string, ids []string,
) {
	if model == nil || len(ids) == 0 {
		return
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var failed []string
	for batch := range slices.Chunk(ids, 1000) {
		if err := engine.DeleteByChunkIDList(cleanup, batch, model.GetDimensions(), kb.Type); err != nil {
			logger.Warnf(cleanup, "Remove %d version vectors: %v", len(batch), err)
			failed = append(failed, batch...)
		}
	}
	// A KB delete may already have completed its own vector sweep.
	if store, ok := s.repo.(retirementStore); ok && len(failed) > 0 {
		saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		if err := store.RetirementStore().RetireVectors(saveCtx, kb, knowledgeID, failed); err != nil {
			logger.Errorf(saveCtx, "Persist vector cleanup for knowledge %s: %v", knowledgeID, err)
		}
	}
}

func knowledgeCustomNameRelocates(customFileName string) bool {
	return strings.Contains(strings.ReplaceAll(customFileName, "\\", "/"), "/")
}

// An insert or replacement may have committed despite a lost acknowledgement.
// Re-read the published path before releasing the upload's binding.
func (s *knowledgeService) discardUnpublishedSource(ctx context.Context, fileSvc interfaces.FileService,
	k *types.Knowledge, filePath string,
) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	current, err := s.repo.GetKnowledgeByID(ctx, k.TenantID, k.ID)
	if (err != nil && !errors.Is(err, repository.ErrKnowledgeNotFound)) || (current != nil && current.FilePath == filePath) {
		logger.Warnf(ctx, "Keeping upload %s: knowledge %s may still reference it (lookup error: %v)", filePath, k.ID, err)
		return
	}
	cleanup := knowledgeFileCleanup{tenantID: k.TenantID, catalog: s.resourceCatalog}
	if err := cleanup.remove(ctx, fileSvc, k.ID, filePath); err != nil {
		logger.Warnf(ctx, "Failed to delete unpublished source %s: %v", filePath, err)
		if store, ok := s.repo.(retirementStore); ok {
			saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			if err := store.RetirementStore().RetireFiles(saveCtx, k.TenantID, k.KnowledgeBaseID, k.ID, []string{filePath}); err != nil {
				logger.Errorf(saveCtx, "Persist file cleanup for knowledge %s: %v", k.ID, err)
			}
		}
	}
}

// mergeKnowledgeMetadata overlays updates on the stored metadata object, so
// entries the caller does not manage (e.g. process overrides) survive.
func mergeKnowledgeMetadata(current types.JSON, updates map[string]string) (types.JSON, error) {
	merged, err := current.Map()
	if err != nil {
		return nil, err
	}
	if merged == nil { // stored JSON null
		merged = map[string]interface{}{}
	}
	for k, v := range updates {
		merged[k] = v
	}
	b, err := json.Marshal(merged)
	if err != nil {
		return nil, err
	}
	return types.JSON(b), nil
}
