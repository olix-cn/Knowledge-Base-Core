package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/application/service/retriever"
	"knowledge-base-core/internal/models/embedding"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

type kbTaskCancelCall struct {
	kbID         string
	knowledgeIDs []string
}

type recordingKBTaskInspector struct {
	repo                 *kbDeleteKBRepo
	calls                []kbTaskCancelCall
	cancelErr            error
	sawSoftDeletedRecord bool
}

func (r *recordingKBTaskInspector) CancelTasksForKnowledge(
	context.Context,
	string,
) (int, int, error) {
	return 0, 0, nil
}

func (r *recordingKBTaskInspector) HasQueuedDeleteTasksForKnowledge(context.Context, string) (bool, error) {
	return false, nil
}

func (r *recordingKBTaskInspector) HasQueuedTasksForKnowledge(context.Context, string) (bool, error) {
	return false, nil
}

func (r *recordingKBTaskInspector) QueuedKnowledgeIDs(context.Context) (map[string]struct{}, error) {
	return map[string]struct{}{}, nil
}

func (r *recordingKBTaskInspector) QueueStats(context.Context) ([]types.QueueStat, bool, error) {
	return nil, true, nil
}

func (r *recordingKBTaskInspector) WorkerServerStats(context.Context) ([]types.WorkerServerStat, bool, error) {
	return nil, true, nil
}

func (r *recordingKBTaskInspector) CancelTasksForKnowledgeBase(
	_ context.Context,
	kbID string,
	knowledgeIDs []string,
) (int, int, error) {
	r.calls = append(r.calls, kbTaskCancelCall{
		kbID:         kbID,
		knowledgeIDs: append([]string(nil), knowledgeIDs...),
	})
	if r.repo != nil && r.repo.deletedID == kbID {
		r.sawSoftDeletedRecord = true
	}
	return 0, 0, r.cancelErr
}

var (
	_ interfaces.TaskInspector              = (*recordingKBTaskInspector)(nil)
	_ interfaces.KnowledgeBaseTaskCanceller = (*recordingKBTaskInspector)(nil)
)

type recordingKBDeleteEnqueuer struct {
	calls int
	task  *asynq.Task
	err   error
}

type recordingKBPendingRepo struct {
	interfaces.TaskPendingOpsRepository
	scopeIDs  []string
	deleteErr error
	saveErr   error
	job       *types.TaskPendingOp
}

func (r *recordingKBPendingRepo) ClaimBatch(
	_ context.Context, taskType, scope, scopeID string, _ int, _ time.Time,
) ([]*types.TaskPendingOp, error) {
	if taskType != types.TypeKBDelete || scope != types.TaskScopeDeletedKB || scopeID != r.job.ScopeID {
		return nil, errors.New("unexpected cleanup scope")
	}
	claimed := *r.job
	return []*types.TaskPendingOp{&claimed}, nil
}

func (r *recordingKBPendingRepo) SaveClaimedPayload(_ context.Context, op *types.TaskPendingOp) error {
	if r.saveErr != nil {
		return r.saveErr
	}
	r.job.Payload = op.Payload
	return nil
}

func (r *recordingKBPendingRepo) FinishClaim(_ context.Context, op *types.TaskPendingOp, completed bool) error {
	if completed {
		r.job = nil
	} else {
		r.job.Op, r.job.FailCount = op.Op, op.FailCount
	}
	return nil
}

// Seed a durable snapshot for tests of a single worker attempt.
func runKBDelete(t *testing.T, svc *knowledgeBaseService, payload types.KBDeletePayload) error {
	t.Helper()
	data, err := json.Marshal(payload)
	require.NoError(t, err)
	if svc.taskPendingRepo == nil {
		svc.taskPendingRepo = &recordingKBPendingRepo{}
	}
	svc.taskPendingRepo.(*recordingKBPendingRepo).job = &types.TaskPendingOp{
		ID: 1, TenantID: payload.TenantID, ScopeID: payload.KnowledgeBaseID, Payload: data,
	}
	return svc.ProcessKBDelete(context.Background(), asynq.NewTask(types.TypeKBDelete, data))
}

func (r *recordingKBPendingRepo) DeleteByScope(_ context.Context, scope, scopeID string) error {
	if scope == types.TaskScopeKnowledgeBase {
		r.scopeIDs = append(r.scopeIDs, scopeID)
	}
	return r.deleteErr
}

func (r *recordingKBDeleteEnqueuer) Enqueue(
	task *asynq.Task,
	_ ...asynq.Option,
) (*asynq.TaskInfo, error) {
	r.calls++
	r.task = task
	return &asynq.TaskInfo{ID: "kb-delete-task"}, r.err
}

func TestDeleteKnowledgeBaseCancelsQueuedTasksBestEffort(t *testing.T) {
	tests := []struct {
		name       string
		cancelErr  error
		pendingErr error
	}{
		{name: "success"},
		{name: "inspector failure", cancelErr: errors.New("redis unavailable")},
		{name: "durable queue failure", pendingErr: errors.New("database unavailable")},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const kbID = "kb-task-cleanup"
			kbRepo := &kbDeleteKBRepo{fakeKBRepo: *newFakeKBRepo()}
			kbRepo.rows[kbID] = &types.KnowledgeBase{ID: kbID, TenantID: 1, Name: "test"}
			inspector := &recordingKBTaskInspector{repo: kbRepo, cancelErr: tt.cancelErr}
			pendingRepo := &recordingKBPendingRepo{deleteErr: tt.pendingErr}
			enqueuer := &recordingKBDeleteEnqueuer{}
			svc := &knowledgeBaseService{
				repo:            kbRepo,
				asynqClient:     enqueuer,
				taskInspector:   inspector,
				taskPendingRepo: pendingRepo,
			}

			err := svc.DeleteKnowledgeBase(ctxWithTenantStorage(1, "local"), kbID)

			require.NoError(t, err)
			require.Len(t, inspector.calls, 1)
			assert.Equal(t, kbID, inspector.calls[0].kbID)
			assert.Empty(t, inspector.calls[0].knowledgeIDs)
			assert.True(t, inspector.sawSoftDeletedRecord)
			assert.Equal(t, []string{kbID}, pendingRepo.scopeIDs)
			assert.Equal(t, 1, enqueuer.calls)
		})
	}
}

type failingKBRowDelete struct{ interfaces.KnowledgeRepository }

func (failingKBRowDelete) DeleteKnowledgeList(context.Context, uint64, []string, map[string][]string) error {
	return errors.New("row delete failed")
}

func TestKBDeleteRecoversLostTriggerAndPartialCleanup(t *testing.T) {
	h := newReparseE2EHarness(t)
	ctx := h.writeCtx()
	doc, _ := h.ingestPDF("doc-delete", "delete.pdf", "# delete me", "summary")
	attachment, err := h.fileSvc.SaveBytes(ctx, []byte("attachment"), doc.TenantID, "data.txt", false)
	require.NoError(t, err)
	require.NoError(t, h.catalog.Bind(ctx, attachment, types.ResourceOwnerKnowledge, doc.ID, types.ResourceRelationAttachment))
	shared, err := h.fileSvc.SaveBytes(ctx, []byte("shared"), doc.TenantID, "shared.txt", false)
	require.NoError(t, err)
	require.NoError(t, h.catalog.Bind(ctx, shared, types.ResourceOwnerKnowledge, doc.ID, types.ResourceRelationAttachment))
	require.NoError(t, h.catalog.Bind(ctx, shared, types.ResourceOwnerMessage, "msg", types.ResourceRelationAttachment))
	// The queued replacement's file is bound but has not become doc.FilePath.
	operations := repository.NewSourceOperations(h.db)
	receipt := &repository.SourceOperation{
		ID: "replacement", TenantID: doc.TenantID, KBID: h.kb.ID, KnowledgeID: doc.ID, CallerID: 1, Status: "accepted",
	}
	_, err = operations.Start(ctx, receipt)
	require.NoError(t, err)
	fh, err := bytesToFileHeader([]byte("# replacement"), "replacement.md")
	require.NoError(t, err)
	_, err = h.svc.ReplaceKnowledgeFile(types.WithSourceOperation(ctx, receipt.ID), doc.ID, fh, "replacement.md", nil)
	require.NoError(t, err)
	jobs := h.queue.takeTasks(types.TypeDocumentProcess)
	require.Len(t, jobs, 1)
	var replacement types.DocumentProcessPayload
	require.NoError(t, json.Unmarshal(jobs[0].Payload(), &replacement))
	require.True(t, resourceReadable(ctx, h.fileSvc, replacement.FilePath))
	require.NoError(t, h.db.Model(doc).Update("storage_size", 13).Error)
	require.NoError(t, h.db.Model(h.tenant).Update("storage_used", 70).Error)

	queue := &recordingKBDeleteEnqueuer{err: errors.New("queue offline")}
	pending := repository.NewTaskPendingOpsRepository(h.db)
	svc := h.searchSvc
	svc.repo = repository.NewKnowledgeBaseRepository(h.db)
	svc.tenantRepo = h.svc.tenantRepo
	svc.taskPendingRepo = pending
	svc.asynqClient = queue
	svc.resourceCatalog = h.catalog
	svc.fileSvc = &transientFileStore{FileService: h.fileSvc, failPath: attachment}

	// No pending table yet: failure to persist the job must undo the soft delete.
	require.Error(t, svc.DeleteKnowledgeBase(ctx, h.kb.ID))
	_, err = svc.repo.GetKnowledgeBaseByID(ctx, h.kb.ID)
	require.NoError(t, err)
	saved, err := operations.Get(ctx, doc.TenantID, receipt.CallerID, receipt.ID)
	require.NoError(t, err)
	require.Equal(t, "accepted", saved.Status)
	require.Zero(t, queue.calls)
	require.NoError(t, h.db.AutoMigrate(&types.TaskPendingOp{}))
	require.NoError(t, svc.DeleteKnowledgeBase(ctx, h.kb.ID))
	require.Equal(t, 1, queue.calls)
	_, err = svc.repo.GetKnowledgeBaseByID(ctx, h.kb.ID)
	require.ErrorIs(t, err, repository.ErrKnowledgeBaseNotFound)
	saved, err = operations.Get(ctx, doc.TenantID, receipt.CallerID, receipt.ID)
	require.NoError(t, err)
	require.Equal(t, "cancelled", saved.Status)
	_, err = operations.Start(ctx, &repository.SourceOperation{ID: "late", TenantID: doc.TenantID, KBID: h.kb.ID})
	require.ErrorIs(t, err, repository.ErrKnowledgeBaseNotFound)

	worker := context.Background()
	queue.err = nil
	housekeeping := &HousekeepingService{db: h.db, task: queue}
	housekeeping.rearmKBDeletes(worker)
	require.Equal(t, 2, queue.calls)
	task := queue.task
	claimed, err := pending.ClaimBatch(worker, types.TypeKBDelete, types.TaskScopeDeletedKB,
		h.kb.ID, 1, time.Now().Add(-kbDeleteClaimTTL))
	require.NoError(t, err)
	require.Len(t, claimed, 1)
	require.NoError(t, svc.ProcessKBDelete(worker, task))
	require.True(t, resourceReadable(ctx, h.fileSvc, doc.FilePath))
	require.NoError(t, h.db.Model(&types.TaskPendingOp{}).Where("id = ?", claimed[0].ID).
		Update("claimed_at", time.Now().Add(-3*time.Hour)).Error)
	// A worker holding the previous timestamp cannot change or acknowledge the job.
	require.Error(t, pending.SaveClaimedPayload(worker, claimed[0]))
	require.Error(t, pending.FinishClaim(worker, claimed[0], false))
	require.Error(t, pending.FinishClaim(worker, claimed[0], true))

	// A crashed worker's claim expires. The first delete unbinds an attachment
	// and fails in storage; the retry has to use the checkpointed reference.
	require.ErrorContains(t, svc.ProcessKBDelete(worker, task), "storage offline")
	require.True(t, resourceReadable(ctx, h.fileSvc, attachment))
	refs, err := h.catalog.ListKnowledgeFiles(ctx, doc.ID)
	require.NoError(t, err)
	require.NotContains(t, refs, attachment)
	svc.kgRepo = failingKBRowDelete{h.svc.repo}
	require.ErrorContains(t, svc.ProcessKBDelete(worker, task), "row delete failed")
	require.False(t, resourceReadable(ctx, h.fileSvc, attachment))
	require.False(t, resourceReadable(ctx, h.fileSvc, doc.FilePath))
	require.False(t, resourceReadable(ctx, h.fileSvc, replacement.FilePath))
	svc.kgRepo = h.svc.repo
	require.NoError(t, svc.ProcessKBDelete(worker, task))
	require.NoError(t, svc.ProcessKBDelete(worker, task))
	require.True(t, resourceReadable(ctx, h.fileSvc, shared))
	remaining, err := h.catalog.Release(ctx, shared, types.ResourceOwnerMessage, "msg")
	require.NoError(t, err)
	require.Zero(t, remaining)
	tenant, err := svc.tenantRepo.GetTenantByID(ctx, doc.TenantID)
	require.NoError(t, err)
	require.Equal(t, int64(57), tenant.StorageUsed)
	require.Empty(t, h.index.points)
	_, err = h.svc.repo.GetKnowledgeByID(ctx, doc.TenantID, doc.ID)
	require.ErrorIs(t, err, repository.ErrKnowledgeNotFound)
	count, err := pending.PendingCount(ctx, types.TypeKBDelete, types.TaskScopeDeletedKB, h.kb.ID)
	require.NoError(t, err)
	require.Zero(t, count)
}

type emptyKBKnowledgeRepo struct {
	interfaces.KnowledgeRepository
}

func (emptyKBKnowledgeRepo) ListKnowledgeByKnowledgeBaseID(
	context.Context,
	uint64,
	string,
) ([]*types.Knowledge, error) {
	return nil, nil
}

func TestProcessKBDeleteRepeatsQueueCleanup(t *testing.T) {
	inspector := &recordingKBTaskInspector{}
	pendingRepo := &recordingKBPendingRepo{}
	svc := &knowledgeBaseService{
		kgRepo:          emptyKBKnowledgeRepo{},
		taskInspector:   inspector,
		taskPendingRepo: pendingRepo,
	}
	err := runKBDelete(t, svc, types.KBDeletePayload{TenantID: 1, KnowledgeBaseID: "kb-race"})

	require.NoError(t, err)
	require.Len(t, inspector.calls, 2)
	for _, call := range inspector.calls {
		assert.Equal(t, "kb-race", call.kbID)
		assert.Empty(t, call.knowledgeIDs)
	}
	assert.Equal(t, []string{"kb-race", "kb-race"}, pendingRepo.scopeIDs)
}

func TestKBDeleteWaitsForFileCheckpointBeforeRemovingFiles(t *testing.T) {
	files := &deleteRecorder{}
	pending := &recordingKBPendingRepo{saveErr: errors.New("snapshot write failed")}
	repo := &kbDeleteTrackingKnowledgeRepo{populatedKBKnowledgeRepo: populatedKBKnowledgeRepo{items: []*types.Knowledge{
		{ID: "doc", KnowledgeBaseID: "kb", FilePath: "local://7/source.pdf"},
	}}}
	svc := &knowledgeBaseService{
		kgRepo: repo, chunkRepo: kbCleanupChunkRepo{}, fileSvc: files, taskPendingRepo: pending,
	}
	err := runKBDelete(t, svc, types.KBDeletePayload{TenantID: 7, KnowledgeBaseID: "kb"})
	require.ErrorIs(t, err, pending.saveErr)
	require.NotNil(t, pending.job)
	require.NotContains(t, string(pending.job.Payload), "source.pdf")
	require.Empty(t, files.deleted)
	require.Zero(t, repo.deleteCalls)
}

func TestKBDeleteRetriesCheckpointAfterDocumentRemoval(t *testing.T) {
	files := &deleteRecorder{}
	svc := &knowledgeBaseService{kgRepo: emptyKBKnowledgeRepo{}, fileSvc: files}
	err := runKBDelete(t, svc, types.KBDeletePayload{
		TenantID: 7, KnowledgeBaseID: "kb-race",
		Files: map[string][]string{"deleted-doc": {"local://7/pending.png"}},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"local://7/pending.png"}, files.deleted)
}

func TestProcessKBDeleteRetainsJobOnPendingCleanupError(t *testing.T) {
	pending := &recordingKBPendingRepo{deleteErr: errors.New("pending cleanup failed")}
	svc := &knowledgeBaseService{kgRepo: emptyKBKnowledgeRepo{}, taskPendingRepo: pending}
	err := runKBDelete(t, svc, types.KBDeletePayload{TenantID: 1, KnowledgeBaseID: "kb-pending"})
	require.ErrorIs(t, err, pending.deleteErr)
	require.NotNil(t, pending.job)
	require.Equal(t, 1, pending.job.FailCount)
}

type populatedKBKnowledgeRepo struct {
	interfaces.KnowledgeRepository
	items []*types.Knowledge
}

func (r populatedKBKnowledgeRepo) ListKnowledgeByKnowledgeBaseID(
	context.Context,
	uint64,
	string,
) ([]*types.Knowledge, error) {
	return r.items, nil
}

func (populatedKBKnowledgeRepo) DeleteKnowledgeList(context.Context, uint64, []string, map[string][]string) error {
	return nil
}

type kbCleanupChunkRepo struct {
	interfaces.ChunkRepository
}

func (kbCleanupChunkRepo) ListImageInfoByKnowledgeIDs(
	context.Context,
	uint64,
	[]string,
) ([]interfaces.ChunkImageInfo, error) {
	return nil, nil
}

func (kbCleanupChunkRepo) DeleteChunksByKnowledgeID(context.Context, uint64, string) error {
	return nil
}

type kbCleanupModelService struct {
	interfaces.ModelService
}

func (kbCleanupModelService) GetEmbeddingModel(context.Context, string) (embedding.Embedder, error) {
	return kbCleanupEmbedder{}, nil
}

type kbCleanupEmbedder struct{}

func (kbCleanupEmbedder) Embed(context.Context, string) ([]float32, error) { return nil, nil }
func (kbCleanupEmbedder) BatchEmbed(context.Context, []string) ([][]float32, error) {
	return nil, nil
}
func (kbCleanupEmbedder) GetModelName() string { return "test" }
func (kbCleanupEmbedder) GetDimensions() int   { return 1 }
func (kbCleanupEmbedder) GetModelID() string   { return "test" }
func (kbCleanupEmbedder) BatchEmbedWithPool(
	context.Context,
	embedding.Embedder,
	[]string,
) ([][]float32, error) {
	return nil, nil
}

func TestProcessKBDeleteCollectsKnowledgeIDsForEveryScrub(t *testing.T) {
	inspector := &recordingKBTaskInspector{}
	svc := &knowledgeBaseService{
		kgRepo: populatedKBKnowledgeRepo{items: []*types.Knowledge{
			{ID: "knowledge-1", KnowledgeBaseID: "kb-1", EmbeddingModelID: "model-1"},
			{ID: "knowledge-2", KnowledgeBaseID: "kb-1", EmbeddingModelID: "model-1"},
		}},
		chunkRepo:     kbCleanupChunkRepo{},
		modelService:  kbCleanupModelService{},
		taskInspector: inspector,
	}
	err := runKBDelete(t, svc, types.KBDeletePayload{TenantID: 1, KnowledgeBaseID: "kb-1"})

	require.NoError(t, err)
	require.Len(t, inspector.calls, 2)
	for _, call := range inspector.calls {
		assert.Equal(t, []string{"knowledge-1", "knowledge-2"}, call.knowledgeIDs)
	}
}

// kbDeleteDeferredRegistry reports a retryable engine-resolution failure from
// the rebuild path, matching what GetOrLoadByStoreID does when the caller
// goes away or the store engine cannot be produced yet.
type kbDeleteDeferredRegistry struct {
	err error
}

func (kbDeleteDeferredRegistry) Register(interfaces.RetrieveEngineService) error { return nil }
func (kbDeleteDeferredRegistry) GetRetrieveEngineService(types.RetrieverEngineType) (
	interfaces.RetrieveEngineService, error,
) {
	return nil, nil
}
func (kbDeleteDeferredRegistry) GetAllRetrieveEngineServices() []interfaces.RetrieveEngineService {
	return nil
}
func (kbDeleteDeferredRegistry) GetByStoreID(string) (interfaces.RetrieveEngineService, error) {
	return nil, errors.New("store not in registry")
}
func (r kbDeleteDeferredRegistry) GetOrLoadByStoreID(
	context.Context, uint64, string,
) (interfaces.RetrieveEngineService, error) {
	return nil, r.err
}

type kbDeleteOwnership struct {
	owned map[string]uint64
}

func (o *kbDeleteOwnership) StoreOwnedBy(_ context.Context, storeID string, tenantID uint64) (bool, error) {
	owner, ok := o.owned[storeID]
	return ok && owner == tenantID, nil
}

type kbDeleteTrackingKnowledgeRepo struct {
	populatedKBKnowledgeRepo
	deleteCalls int
}

func (r *kbDeleteTrackingKnowledgeRepo) DeleteKnowledgeList(context.Context, uint64, []string, map[string][]string) error {
	r.deleteCalls++
	return nil
}

func TestProcessKBDeleteEngineResolutionFailureRetries(t *testing.T) {
	const storeID = "00000000-0000-0000-0000-0000000000dd"
	storeIDPtr := storeID
	repo := &kbDeleteTrackingKnowledgeRepo{populatedKBKnowledgeRepo: populatedKBKnowledgeRepo{items: []*types.Knowledge{
		{ID: "knowledge-1", KnowledgeBaseID: "kb-1", EmbeddingModelID: "model-1"},
	}}}
	svc := &knowledgeBaseService{
		kgRepo:         repo,
		chunkRepo:      kbCleanupChunkRepo{},
		modelService:   kbCleanupModelService{},
		retrieveEngine: kbDeleteDeferredRegistry{err: context.Canceled},
		ownership:      &kbDeleteOwnership{owned: map[string]uint64{storeID: 1}},
	}
	err := runKBDelete(t, svc, types.KBDeletePayload{
		TenantID:        1,
		KnowledgeBaseID: "kb-1",
		VectorStoreID:   &storeIDPtr,
	})

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, 0, repo.deleteCalls, "knowledge rows must not be deleted when engine resolution is deferred")
}

func TestProcessKBDeleteUnavailableStoreRetries(t *testing.T) {
	const storeID = "00000000-0000-0000-0000-0000000000ee"
	storeIDPtr := storeID
	repo := &kbDeleteTrackingKnowledgeRepo{populatedKBKnowledgeRepo: populatedKBKnowledgeRepo{items: []*types.Knowledge{
		{ID: "knowledge-1", KnowledgeBaseID: "kb-1", EmbeddingModelID: "model-1"},
	}}}
	svc := &knowledgeBaseService{
		kgRepo:         repo,
		chunkRepo:      kbCleanupChunkRepo{},
		modelService:   kbCleanupModelService{},
		retrieveEngine: kbDeleteDeferredRegistry{err: retriever.ErrVectorStoreUnavailable},
		ownership:      &kbDeleteOwnership{owned: map[string]uint64{storeID: 1}},
	}
	err := runKBDelete(t, svc, types.KBDeletePayload{
		TenantID:        1,
		KnowledgeBaseID: "kb-1",
		VectorStoreID:   &storeIDPtr,
	})

	require.ErrorIs(t, err, retriever.ErrVectorStoreUnavailable)
	assert.Equal(t, 0, repo.deleteCalls, "knowledge rows must not be deleted when engine resolution is deferred")
}

func TestCancelTasksForKnowledgeBaseForwardsKnowledgeIDs(t *testing.T) {
	inspector := &recordingKBTaskInspector{}
	svc := &knowledgeBaseService{taskInspector: inspector}

	svc.cancelTasksForKnowledgeBase(
		context.Background(),
		"kb-1",
		[]string{"knowledge-1", "knowledge-2"},
	)

	require.Len(t, inspector.calls, 1)
	assert.Equal(t, "kb-1", inspector.calls[0].kbID)
	assert.Equal(t, []string{"knowledge-1", "knowledge-2"}, inspector.calls[0].knowledgeIDs)
}
