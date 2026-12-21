package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/application/service/retriever"
	"knowledge-base-core/internal/models/embedding"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

func TestFAQPartialFailureCountsAgree(t *testing.T) {
	f := newFAQWriteFixture(t)
	sqlDB, err := f.db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	p := &types.FAQImportPayload{TenantID: 7, KBID: "kb", KnowledgeID: "faq", TaskID: "partial", Mode: types.FAQBatchModeAppend}
	progress := &types.FAQImportProgress{TaskID: p.TaskID, KBID: p.KBID, ValidEntryIndices: []int{0, 1, 2}, FailedCount: 1, PartialFailedCount: 1}
	require.NoError(t, f.svc.finalizeFAQValidation(f.ctx, p, progress, 5))
	saved, err := f.svc.GetFAQImportProgress(f.ctx, p.TaskID)
	require.NoError(t, err)
	row, err := f.svc.repo.GetKnowledgeByID(f.ctx, 7, "faq")
	require.NoError(t, err)
	result, err := row.GetLastFAQImportResult()
	require.NoError(t, err)
	require.NotNil(t, result)
	details := faqImportActivityDetails(p, saved, 5)
	require.Equal(t, []any{2, 1, 1, 1}, []any{details["count"], details["partial_failed"], details["failed"], details["skipped"]})
	require.Equal(t, []int{2, 1, 1, 1}, []int{result.SuccessCount, result.PartialFailedCount, result.FailedCount, result.SkippedCount})
	require.Equal(t, []int{2, 1, 1, 1}, []int{saved.SuccessCount, saved.PartialFailedCount, saved.FailedCount, saved.SkippedCount})
}

type lastBatchFailure struct {
	parentChildRetrieveEngine
	calls   int
	removed []string
}

func (e *lastBatchFailure) BatchIndex(ctx context.Context, model embedding.Embedder, entries []*types.IndexInfo, kinds []types.RetrieverType) error {
	e.calls++
	if e.calls == 2 {
		return errors.New("final batch unavailable")
	}
	return e.parentChildRetrieveEngine.BatchIndex(ctx, model, entries, kinds)
}

func (e *lastBatchFailure) DeleteByChunkIDList(_ context.Context, ids []string, _ int, _ string) error {
	e.removed = append(e.removed, ids...)
	return nil
}

func TestFAQReplaceLastBatchFailureAndRetry(t *testing.T) {
	f := newFAQWriteFixture(t)
	sqlDB, err := f.db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, f.db.AutoMigrate(&repository.SourceCleanup{}))
	engine := &lastBatchFailure{}
	f.svc.retrieveEngine = &fakeFanoutRegistry{byStore: map[string]interfaces.RetrieveEngineService{*f.kb.VectorStoreID: engine}}
	f.svc.modelService = parentChildModelService{embedder: parentChildEmbedder{}}
	payload := &types.FAQBatchUpsertPayload{Mode: types.FAQBatchModeReplace}
	for i := 0; i <= faqImportBatchSize; i++ {
		payload.Entries = append(payload.Entries, types.FAQEntryPayload{StandardQuestion: fmt.Sprintf("Question %d", i), Answers: []string{"Answer"}, TagID: 11})
	}
	run := func() error {
		return f.svc.executeFAQImport(f.ctx, "retry", f.kb.ID, payload, 7, 0, &types.FAQImportProgress{TaskID: "retry", KBID: f.kb.ID})
	}
	require.ErrorContains(t, run(), "final batch unavailable")
	require.NotContains(t, engine.removed, "one")
	var rows []types.Chunk
	require.NoError(t, f.db.Where("knowledge_id = ?", "faq").Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, "one", rows[0].ID)
	require.NoError(t, run())
	require.NoError(t, run())
	require.NoError(t, f.db.Where("knowledge_id = ?", "faq").Find(&rows).Error)
	require.Len(t, rows, len(payload.Entries))
	seen := map[string]bool{}
	for _, row := range rows {
		require.NotEmpty(t, row.ContentHash)
		require.False(t, seen[row.ContentHash])
		seen[row.ContentHash] = true
	}
}

type transientFileStore struct {
	interfaces.FileService
	failPath string
	calls    int
}

func (s *transientFileStore) DeleteFile(ctx context.Context, path string) error {
	if s.failPath != "" && path != s.failPath {
		return s.FileService.DeleteFile(ctx, path)
	}
	s.calls++
	if s.calls == 1 {
		return errors.New("storage offline")
	}
	return s.FileService.DeleteFile(ctx, path)
}

type permanentFailureFileStore struct {
	interfaces.FileService
	calls int
}

func (s *permanentFailureFileStore) DeleteFile(context.Context, string) error {
	s.calls++
	return errors.New("storage permanently unavailable")
}

func TestRetirementAbandonsAfterMaxAttempts(t *testing.T) {
	h := newReparseE2EHarness(t)
	ctx := h.writeCtx()
	k, _ := h.ingestPDF("abandon-doc", "active-abandon.pdf", "# active body", "active")
	fh, err := bytesToFileHeader([]byte("retired source"), "retired-abandon.pdf")
	require.NoError(t, err)
	old, err := h.fileSvc.SaveFile(ctx, fh, k.TenantID, k.ID)
	require.NoError(t, err)
	files := &permanentFailureFileStore{FileService: h.fileSvc}
	h.svc.fileSvc = files
	job := repository.SourceCleanup{
		ID: "dead", TenantID: k.TenantID, KBID: k.KnowledgeBaseID, KnowledgeID: k.ID,
		Kind: "file", Resource: old, Attempts: sourceCleanupMaxAttempts - 1,
		RetryAt: time.Now().UTC().Add(-time.Minute),
	}
	require.NoError(t, h.db.Create(&job).Error)
	store := repository.NewSourceOperations(h.db)
	h.svc.drainRetired(ctx, store, nil)
	require.Equal(t, 1, files.calls)
	var saved repository.SourceCleanup
	require.NoError(t, h.db.First(&saved, "id = ?", "dead").Error)
	require.Equal(t, sourceCleanupMaxAttempts, saved.Attempts)
	require.NotNil(t, saved.AbandonedAt)
	h.svc.drainRetired(ctx, store, nil)
	require.Equal(t, 1, files.calls, "abandoned cleanup jobs must not be retried")
}

func TestRetirementRetriesOnlyUnreferencedFiles(t *testing.T) {
	h := newReparseE2EHarness(t)
	ctx := h.writeCtx()
	k, _ := h.ingestPDF("retire-doc", "active.pdf", "# active body", "active")
	fh, err := bytesToFileHeader([]byte("retired source"), "retired.pdf")
	require.NoError(t, err)
	old, err := h.fileSvc.SaveFile(ctx, fh, k.TenantID, k.ID)
	require.NoError(t, err)
	files := &transientFileStore{FileService: h.fileSvc}
	h.svc.fileSvc = files
	for i, path := range []string{k.FilePath, old} {
		require.NoError(t, h.db.Create(&repository.SourceCleanup{ID: fmt.Sprint(i), TenantID: k.TenantID, KBID: k.KnowledgeBaseID, KnowledgeID: k.ID, Kind: "file", Resource: path, RetryAt: time.Now().UTC().Add(-time.Minute)}).Error)
	}
	store := repository.NewSourceOperations(h.db)
	h.svc.drainRetired(ctx, store, nil)
	require.Equal(t, 1, files.calls)
	require.True(t, resourceReadable(ctx, h.fileSvc, old))
	require.NoError(t, h.db.Model(&repository.SourceCleanup{}).Where("attempts = 1").Update("retry_at", time.Now().UTC().Add(-time.Minute)).Error)
	h.svc.drainRetired(ctx, store, nil)
	require.Equal(t, 2, files.calls)
	require.False(t, resourceReadable(ctx, h.fileSvc, old))
	require.True(t, resourceReadable(ctx, h.fileSvc, k.FilePath))
}

func TestFailedVectorRemovalRetriesOnlyUnreferencedFailedBatch(t *testing.T) {
	h := newReparseE2EHarness(t)
	ctx := h.writeCtx()
	doc, _ := h.ingestPDF("retry-vectors", "active.pdf", "active body", "summary")
	var chunk types.Chunk
	require.NoError(t, h.db.Where("knowledge_id = ?", doc.ID).First(&chunk).Error)
	require.Contains(t, h.index.points, chunk.ID)
	engine, err := retriever.CreateRetrieveEngineForKB(ctx, h.svc.retrieveEngine, nil, doc.TenantID, nil)
	require.NoError(t, err)
	ids := make([]string, 1000)
	for i := range ids {
		ids[i] = fmt.Sprintf("retired-%d", i)
	}
	h.index.failDeleteID = chunk.ID
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	h.svc.removeVersionVectors(cancelled, engine, h.models.models["embed-4d"], h.kb, doc.ID, append(ids, chunk.ID))
	var jobs []repository.SourceCleanup
	require.NoError(t, h.db.Find(&jobs).Error)
	require.Len(t, jobs, 1)
	job := jobs[0]
	require.Equal(t, "vectors", job.Kind)
	require.Equal(t, "embed-4d", job.ModelID)
	require.JSONEq(t, fmt.Sprintf(`[%q]`, chunk.ID), job.Resource)

	// A retry must keep the live chunk and use the original dimension even
	// if the KB is reconfigured before the chunk is retired.
	h.index.failDeleteID = ""
	require.NoError(t, h.db.Model(h.kb).Update("embedding_model_id", "embed-8d").Error)
	store := repository.NewSourceOperations(h.db)
	h.svc.drainRetired(ctx, store, doc)
	require.Contains(t, h.index.points, chunk.ID)
	require.NoError(t, h.db.First(&job).Error)
	require.Equal(t, 1, job.Attempts)
	require.NoError(t, h.svc.chunkRepo.DeleteChunks(ctx, doc.TenantID, []string{chunk.ID}))
	require.NoError(t, h.db.Model(&job).Update("retry_at", time.Now().UTC().Add(-time.Minute)).Error)
	h.svc.drainRetired(ctx, store, nil)
	require.NotContains(t, h.index.points, chunk.ID)
	require.NoError(t, h.db.Find(&jobs).Error)
	require.Empty(t, jobs)
}

func TestRetirementAfterKBDeletionKeepsTenantScope(t *testing.T) {
	h := newReparseE2EHarness(t)
	ctx := h.writeCtx()
	doc, _ := h.ingestPDF("retired-doc", "retired.pdf", "# old body", "summary")
	var ids []string
	require.NoError(t, h.db.Model(&types.Chunk{}).Where("knowledge_id = ?", doc.ID).Pluck("id", &ids).Error)
	require.NotEmpty(t, ids)
	require.NotEmpty(t, h.index.points)
	require.NoError(t, h.db.Delete(h.kb).Error)
	require.NoError(t, h.svc.chunkRepo.DeleteChunksByKnowledgeID(ctx, doc.TenantID, doc.ID))
	require.NoError(t, h.svc.repo.DeleteKnowledge(ctx, doc.TenantID, doc.ID))
	store := repository.NewSourceOperations(h.db)
	job := repository.SourceCleanup{
		TenantID: doc.TenantID, KBID: h.kb.ID, KnowledgeID: doc.ID, Kind: "file", Resource: doc.FilePath,
	}
	other := &types.Tenant{ID: doc.TenantID + 1, Name: "other"}
	require.NoError(t, h.db.Create(other).Error)
	job.TenantID = other.ID
	require.Error(t, h.svc.removeRetired(ctx, store, job))
	require.True(t, resourceReadable(ctx, h.fileSvc, doc.FilePath))
	job.TenantID = doc.TenantID
	require.NoError(t, h.svc.removeRetired(ctx, store, job))
	require.False(t, resourceReadable(ctx, h.fileSvc, doc.FilePath))
	data, err := json.Marshal(ids)
	require.NoError(t, err)
	job.Kind, job.Resource, job.ModelID = "vectors", string(data), doc.EmbeddingModelID
	require.NoError(t, h.svc.removeRetired(ctx, store, job))
	require.Empty(t, h.index.points)
}

type ambiguousPublish struct {
	interfaces.KnowledgeRepository
	store *repository.SourceOperations
}

func (r ambiguousPublish) RetirementStore() *repository.SourceOperations { return r.store }

func (r ambiguousPublish) PublishChunks(ctx context.Context, current *types.Knowledge, values map[string]interface{}, added []*types.Chunk, retired []string, size int64) error {
	if err := r.KnowledgeRepository.PublishChunks(ctx, current, values, added, retired, size); err != nil {
		return err
	}
	return errors.New("commit acknowledgement lost")
}

func TestSourceOperationTerminalStates(t *testing.T) {
	for _, scenario := range []string{"cancelled", "embedding_failure", "lost_commit_ack"} {
		t.Run(scenario, func(t *testing.T) {
			h := newReparseE2EHarness(t)
			ctx := h.writeCtx()
			k, _ := h.ingestPDF("doc-accept", "original.pdf", "# Previous\n\noriginal body", "summary")
			store := repository.NewSourceOperations(h.db)
			op := &repository.SourceOperation{ID: "op-accept", TenantID: k.TenantID, KBID: k.KnowledgeBaseID, KnowledgeID: k.ID, CallerID: 8, RequestKey: "one", Status: "accepted"}
			fresh, err := store.Start(ctx, op)
			require.NoError(t, err)
			require.True(t, fresh)
			fh, err := bytesToFileHeader([]byte("# New\n\nnew body"), "candidate.md")
			require.NoError(t, err)
			_, err = h.svc.ReplaceKnowledgeFile(types.WithSourceOperation(ctx, op.ID), k.ID, fh, "candidate.md", nil, k.FileHash)
			require.NoError(t, err)
			expected := "published"
			switch scenario {
			case "cancelled":
				expected = "cancelled"
				_, err = h.svc.CancelKnowledgeParse(ctx, k.ID)
				require.NoError(t, err)
			case "embedding_failure":
				expected = "failed"
				h.models.models["embed-4d"].failNextN = 20
			case "lost_commit_ack":
				h.svc.repo = ambiguousPublish{h.svc.repo, store}
			}
			jobs := h.queue.takeTasks(types.TypeDocumentProcess)
			require.Len(t, jobs, 1)
			err = h.svc.ProcessDocument(types.WithTaskRetryMetadata(context.Background(), 3, 3), jobs[0])
			if expected == "failed" {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			saved, err := store.Get(ctx, k.TenantID, 8, op.ID)
			require.NoError(t, err)
			require.Equal(t, expected, saved.Status)
			current, err := h.svc.repo.GetKnowledgeByID(ctx, k.TenantID, k.ID)
			require.NoError(t, err)
			require.True(t, resourceReadable(ctx, h.fileSvc, current.FilePath))
			require.Empty(t, current.GetMetadata()[replacementTokenKey])
			h.models.models["embed-4d"].failNextN = 0
			hits := h.vectorSearchWithModel("embed-4d", "body")
			require.Len(t, hits, 1)
			if expected == "published" {
				require.Equal(t, "candidate.md", current.FileName)
				require.Contains(t, hits[0].Content, "new body")
			} else {
				require.Equal(t, k.FilePath, current.FilePath)
				require.Equal(t, k.StorageSize, current.StorageSize)
				require.Contains(t, hits[0].Content, "original body")
			}
		})
	}
}
