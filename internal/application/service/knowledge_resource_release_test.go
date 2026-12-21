package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/infrastructure/docparser"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

// deleteRecorder captures which files a cleanup actually removed.
type deleteRecorder struct {
	fakeFileService
	deleted []string
}

func (f *deleteRecorder) DeleteFile(_ context.Context, filePath string) error {
	f.deleted = append(f.deleted, filePath)
	return nil
}

func handleRef(char string) string {
	return types.BuildResourcePath(strings.Repeat(char, types.ResourceHandleLength))
}

func TestDeleteExtractedImagesKeepsFilesAnotherOwnerStillClaims(t *testing.T) {
	shared := handleRef("a")    // also shown by the chat message it was saved from
	exclusive := handleRef("b") // only this knowledge references it
	legacy := "local://7/exports/old.png"

	catalog := &fakeCatalog{releaseRemaining: map[string]int64{shared: 1, exclusive: 0}}
	files := &deleteRecorder{}

	deleteExtractedImages(
		context.Background(), files,
		knowledgeResourceOwners(catalog, "kn-1"),
		[]string{shared, exclusive, legacy},
	)

	want := []string{exclusive, legacy}
	if len(files.deleted) != len(want) {
		t.Fatalf("deleted %v, want %v", files.deleted, want)
	}
	for i, url := range want {
		if files.deleted[i] != url {
			t.Fatalf("deleted[%d] = %q, want %q", i, files.deleted[i], url)
		}
	}
	if len(catalog.releases) != 3 {
		t.Fatalf("released %v, want one call per reference", catalog.releases)
	}
	if got := catalog.releases[0]; got != shared+"|"+types.ResourceOwnerKnowledge+"|kn-1" {
		t.Fatalf("unexpected release call %q", got)
	}
}

// A knowledge base delete releases every entry's claim before deciding, so a
// file shared between two entries of the same base is still removed.
func TestDeleteExtractedImagesReleasesEveryOwnerBeforeDeciding(t *testing.T) {
	shared := handleRef("c")
	catalog := &fakeCatalog{releaseRemaining: map[string]int64{shared: 0}}
	files := &deleteRecorder{}

	deleteExtractedImages(
		context.Background(), files,
		knowledgeResourceOwners(catalog, "kn-1", "kn-2"),
		[]string{shared},
	)

	if len(files.deleted) != 1 {
		t.Fatalf("deleted %v, want the shared file removed once", files.deleted)
	}
	if len(catalog.releases) != 2 {
		t.Fatalf("released %v, want both owners released", catalog.releases)
	}
}

// An unreadable binding count must not destroy bytes: an orphaned blob can be
// reclaimed later, an image missing from a document nobody deleted cannot.
func TestDeleteExtractedImagesKeepsFileWhenReleaseFails(t *testing.T) {
	catalog := &fakeCatalog{releaseErr: errors.New("db down")}
	files := &deleteRecorder{}

	deleteExtractedImages(
		context.Background(), files,
		knowledgeResourceOwners(catalog, "kn-1"),
		[]string{handleRef("d")},
	)

	if len(files.deleted) != 0 {
		t.Fatalf("deleted %v, want nothing deleted while the count is unknown", files.deleted)
	}
}

// Without a catalog the guard is inert and cleanup behaves as it always did.
func TestDeleteExtractedImagesWithoutCatalogDeletesEverything(t *testing.T) {
	files := &deleteRecorder{}
	urls := []string{handleRef("e"), "local://7/exports/x.png"}

	deleteExtractedImages(context.Background(), files, knowledgeResourceOwners(nil, "kn-1"), urls)

	if len(files.deleted) != len(urls) {
		t.Fatalf("deleted %v, want %v", files.deleted, urls)
	}
}

func TestCollectKnowledgeFilesIncludesOwnerBindings(t *testing.T) {
	legacy := "local://7/exports/old.png"
	bound := handleRef("m")
	catalog := &fakeCatalog{
		ownerRefs:        map[string][]string{"kn-1": {bound}},
		releaseRemaining: map[string]int64{bound: 0},
	}
	files := &deleteRecorder{}

	paths := make(map[string][]string)
	infos := []interfaces.ChunkImageInfo{{KnowledgeID: "kn-1", ImageInfo: `[{"url":"` + legacy + `"}]`}}
	changed, err := collectKnowledgeFiles(t.Context(), catalog, []*types.Knowledge{{ID: "kn-1"}}, infos, paths)
	require.NoError(t, err)
	require.True(t, changed)
	deleteExtractedImages(context.Background(), files, knowledgeResourceOwners(catalog, "kn-1"), paths["kn-1"])

	want := []string{legacy, bound}
	if len(files.deleted) != len(want) {
		t.Fatalf("deleted %v, want %v", files.deleted, want)
	}
	for i, url := range want {
		if files.deleted[i] != url {
			t.Fatalf("deleted[%d] = %q, want %q", i, files.deleted[i], url)
		}
	}
}

func TestCollectKnowledgeFilesReleasesMarkdownOnlyBindings(t *testing.T) {
	bound := handleRef("n")
	catalog := &fakeCatalog{
		ownerRefs:        map[string][]string{"kn-1": {bound}},
		releaseRemaining: map[string]int64{bound: 0},
	}
	files := &deleteRecorder{}

	paths := make(map[string][]string)
	_, err := collectKnowledgeFiles(t.Context(), catalog, []*types.Knowledge{{ID: "kn-1"}}, nil, paths)
	require.NoError(t, err)
	deleteExtractedImages(context.Background(), files, knowledgeResourceOwners(catalog, "kn-1"), paths["kn-1"])

	if len(files.deleted) != 1 || files.deleted[0] != bound {
		t.Fatalf("deleted %v, want markdown-bound handle %q", files.deleted, bound)
	}
}

// Cleanup runs before a re-index (manual update, reparse), not before the
// knowledge goes away. A markdown-only attachment never appears in ImageInfo,
// so unioning the catalog bindings in here released it, DeleteFile marked the
// resource deleted, and the re-claim that follows could no longer resolve the
// handle -- the republished body was left pointing at a deleted image. The
// file and its binding must both outlive the cleanup.
func TestCleanupKeepsMarkdownOnlyAttachment(t *testing.T) {
	catalog, _ := newResourceCatalogForTest(t)
	handle, err := catalog.Register(
		context.Background(), 7, "local://7/exports/markdown-only.png",
		interfaces.ResourceRegistration{Kind: "image"},
	)
	if err != nil {
		t.Fatalf("register markdown-only image: %v", err)
	}
	if err := catalog.Bind(
		context.Background(), handle, types.ResourceOwnerKnowledge, "doc",
		types.ResourceRelationAttachment,
	); err != nil {
		t.Fatalf("bind markdown-only image: %v", err)
	}

	f := newDocumentWriteFixture(t)
	f.svc.resourceCatalog = catalog
	if err := f.db.Model(&types.Tenant{}).Where("id = ?", 7).Update("storage_used", 12).Error; err != nil {
		t.Fatal(err)
	}
	row, err := f.repo.GetKnowledgeByID(f.ctx, 7, "doc")
	if err != nil {
		t.Fatalf("load knowledge: %v", err)
	}
	// The fixture chunk carries no ImageInfo, which is what makes this case
	// invisible to the pre-change release set.
	if err := f.svc.cleanupKnowledgeResources(f.ctx, row); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	var tenant types.Tenant
	if err := f.db.First(&tenant, 7).Error; err != nil || tenant.StorageUsed != 7 {
		t.Fatalf("tenant usage after cleanup = %d, want 7, error = %v", tenant.StorageUsed, err)
	}

	if len(f.files.deleted) != 0 {
		t.Fatalf("cleanup deleted %v, want the solely owned image kept", f.files.deleted)
	}
	refs, err := catalog.ListReferencesByOwner(f.ctx, types.ResourceOwnerKnowledge, "doc")
	if err != nil {
		t.Fatalf("list owner references: %v", err)
	}
	if len(refs) != 1 || refs[0] != handle {
		t.Fatalf("owner references = %v, want the attachment %q still bound", refs, handle)
	}
	// Still resolvable, so the re-claim after cleanup can bind it again.
	resource, err := catalog.Resolve(f.ctx, handle)
	if err != nil || resource == nil {
		t.Fatalf("resolve after cleanup = (%v, %v), want the live resource", resource, err)
	}
}

// The delete paths keep the union: the knowledge is going away, so a
// markdown-only attachment has no re-claim to survive for.
func TestKnowledgeDeleteReleasesMarkdownOnlyAttachment(t *testing.T) {
	catalog, _ := newResourceCatalogForTest(t)
	handle, err := catalog.Register(
		context.Background(), 7, "local://7/exports/markdown-only.png",
		interfaces.ResourceRegistration{Kind: "image"},
	)
	if err != nil {
		t.Fatalf("register markdown-only image: %v", err)
	}
	if err := catalog.Bind(
		context.Background(), handle, types.ResourceOwnerKnowledge, "doc",
		types.ResourceRelationAttachment,
	); err != nil {
		t.Fatalf("bind markdown-only image: %v", err)
	}

	f := newDocumentWriteFixture(t)
	f.svc.resourceCatalog = catalog
	if err := f.svc.DeleteKnowledge(f.ctx, "doc"); err != nil {
		t.Fatalf("delete knowledge: %v", err)
	}

	if len(f.files.deleted) != 1 || f.files.deleted[0] != handle {
		t.Fatalf("deleted %v, want the released markdown-only handle %q", f.files.deleted, handle)
	}
	refs, err := catalog.ListReferencesByOwner(f.ctx, types.ResourceOwnerKnowledge, "doc")
	if err != nil {
		t.Fatalf("list owner references: %v", err)
	}
	if len(refs) != 0 {
		t.Fatalf("owner references = %v, want every claim released", refs)
	}
}

func TestOnlyPermanentDeletionIncludesSourceFileBinding(t *testing.T) {
	catalog, _ := newResourceCatalogForTest(t)
	ctx := context.Background()
	image, err := catalog.Register(ctx, 7, "local://7/exports/a.png", interfaces.ResourceRegistration{})
	if err != nil {
		t.Fatalf("register image: %v", err)
	}
	source, err := catalog.Register(ctx, 7, "local://7/docs/source.pdf", interfaces.ResourceRegistration{})
	if err != nil {
		t.Fatalf("register source: %v", err)
	}
	if err := catalog.Bind(
		ctx, image, types.ResourceOwnerKnowledge, "kn-1", types.ResourceRelationExtractedImage,
	); err != nil {
		t.Fatalf("bind image: %v", err)
	}
	if err := catalog.Bind(
		ctx, source, types.ResourceOwnerKnowledge, "kn-1", types.ResourceRelationSourceFile,
	); err != nil {
		t.Fatalf("bind source: %v", err)
	}

	urls, err := catalog.ListReferencesByOwner(ctx, types.ResourceOwnerKnowledge, "kn-1")
	require.NoError(t, err)
	require.Equal(t, []string{image}, urls)
	files := make(map[string][]string)
	_, err = collectKnowledgeFiles(ctx, catalog, []*types.Knowledge{{ID: "kn-1", FilePath: source}}, nil, files)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{image, source}, files["kn-1"])
}

func TestLateImageBindingsAreRetiredAfterKBDelete(t *testing.T) {
	h := newReparseE2EHarness(t)
	ctx := h.writeCtx()
	doc := &types.Knowledge{ID: "late-doc", TenantID: h.tenant.ID, KnowledgeBaseID: h.kb.ID}
	require.NoError(t, h.db.Create(doc).Error)
	require.NoError(t, h.db.Delete(h.kb).Error)
	require.NoError(t, h.db.Delete(doc).Error)
	image, err := h.fileSvc.SaveBytes(ctx, []byte("late image"), doc.TenantID, "image.png", false)
	require.NoError(t, err)
	shared, err := h.fileSvc.SaveBytes(ctx, []byte("shared image"), doc.TenantID, "shared.png", false)
	require.NoError(t, err)
	require.NoError(t, h.catalog.Bind(ctx, shared, types.ResourceOwnerMessage, "msg", types.ResourceRelationAttachment))
	h.svc.bindStoredImages(ctx, doc, []docparser.StoredImage{{ServingURL: image}, {ServingURL: shared}})
	h.svc.drainRetired(ctx, repository.NewSourceOperations(h.db), nil)
	require.False(t, resourceReadable(ctx, h.fileSvc, image))
	require.True(t, resourceReadable(ctx, h.fileSvc, shared))
	refs, err := h.catalog.ListKnowledgeFiles(ctx, doc.ID)
	require.NoError(t, err)
	require.Empty(t, refs)
}

func TestInlineRollbackKeepsReusedImagesAndCanRetryFailedDeletes(t *testing.T) {
	h := newReparseE2EHarness(t)
	ctx := h.writeCtx()
	data := []byte("shared image")
	first, err := h.fileSvc.SaveBytes(ctx, data, h.tenant.ID, "first.png", false)
	require.NoError(t, err)
	require.NoError(t, h.catalog.Bind(ctx, first, types.ResourceOwnerMessage, "msg", types.ResourceRelationAttachment))
	reused, err := h.fileSvc.SaveBytes(ctx, data, h.tenant.ID, "second.png", false)
	require.NoError(t, err)
	require.Equal(t, first, reused)
	images := []docparser.StoredImage{{Inline: true, ServingURL: reused}}
	cleanupUnboundInlineImages(ctx, h.fileSvc, images)
	require.True(t, resourceReadable(ctx, h.fileSvc, first))

	remaining, err := h.catalog.Release(ctx, first, types.ResourceOwnerMessage, "msg")
	require.NoError(t, err)
	require.Zero(t, remaining)
	offline := errors.New("storage offline")
	require.ErrorIs(t, h.catalog.DeleteIfUnbound(ctx, first, func(string) error { return offline }), offline)
	require.True(t, resourceReadable(ctx, h.fileSvc, first))
	cleanupUnboundInlineImages(ctx, h.fileSvc, images)
	require.False(t, resourceReadable(ctx, h.fileSvc, first))
}

func TestUnpublishedUploadCleanupRetriesAfterStorageFailure(t *testing.T) {
	h := newReparseE2EHarness(t)
	ctx := h.writeCtx()
	doc := &types.Knowledge{ID: "unpublished", TenantID: h.tenant.ID, KnowledgeBaseID: h.kb.ID}
	fh, err := bytesToFileHeader([]byte("not committed"), "unpublished.md")
	require.NoError(t, err)
	ref, err := h.fileSvc.SaveFile(ctx, fh, doc.TenantID, doc.ID)
	require.NoError(t, err)
	files := &transientFileStore{FileService: h.fileSvc, failPath: ref}
	h.svc.discardUnpublishedSource(ctx, files, doc, ref)
	require.Equal(t, 1, files.calls)
	require.True(t, resourceReadable(ctx, h.fileSvc, ref))
	h.svc.drainRetired(ctx, repository.NewSourceOperations(h.db), nil)
	require.False(t, resourceReadable(ctx, h.fileSvc, ref))
}

func TestDocumentDeletionKeepsSharedSourceAndRemovesUnpublishedReplacement(t *testing.T) {
	f := newDocumentWriteFixture(t)
	catalog, _ := newResourceCatalogForTest(t)
	f.svc.resourceCatalog = catalog
	source, err := catalog.Register(f.ctx, 7, "local://7/current.pdf", interfaces.ResourceRegistration{})
	require.NoError(t, err)
	next, err := catalog.Register(f.ctx, 7, "local://7/next.pdf", interfaces.ResourceRegistration{})
	require.NoError(t, err)
	for _, ref := range []string{source, next} {
		require.NoError(t, catalog.Bind(f.ctx, ref, types.ResourceOwnerKnowledge, "doc", types.ResourceRelationSourceFile))
	}
	require.NoError(t, catalog.Bind(f.ctx, source, types.ResourceOwnerMessage, "msg", types.ResourceRelationAttachment))
	require.NoError(t, f.db.Model(&types.Knowledge{}).Where("id = ?", "doc").Update("file_path", source).Error)
	require.NoError(t, f.svc.DeleteKnowledge(f.ctx, "doc"))
	require.Equal(t, []string{next}, f.files.deleted)
	refs, err := catalog.ListKnowledgeFiles(f.ctx, "doc")
	require.NoError(t, err)
	require.Empty(t, refs)
}

func TestDocumentCleanupSurvivesRestartAndAnUnboundFileRetry(t *testing.T) {
	h := newReparseE2EHarness(t)
	ctx := h.writeCtx()
	doc := &types.Knowledge{ID: "doc", TenantID: h.tenant.ID, KnowledgeBaseID: h.kb.ID}
	require.NoError(t, h.db.Create(doc).Error)
	// The image arrived after the initial scan. Simulate a shutdown immediately
	// after committing the delete, before the request can drain the job.
	image, err := h.fileSvc.SaveBytes(ctx, []byte("late"), doc.TenantID, "late.png", false)
	require.NoError(t, err)
	require.NoError(t, h.catalog.Bind(ctx, image, types.ResourceOwnerKnowledge, doc.ID, types.ResourceRelationExtractedImage))
	require.NoError(t, h.svc.repo.DeleteKnowledgeList(ctx, doc.TenantID, []string{doc.ID}, map[string][]string{}))
	store := repository.NewSourceOperations(h.db)
	h.svc.fileSvc = &transientFileStore{FileService: h.fileSvc, failPath: image}
	h.svc.drainRetired(ctx, store, nil)
	refs, err := h.catalog.ListKnowledgeFiles(ctx, doc.ID)
	require.NoError(t, err)
	require.Empty(t, refs)
	require.True(t, resourceReadable(ctx, h.fileSvc, image))
	var job repository.SourceCleanup
	require.NoError(t, h.db.First(&job).Error)
	require.Equal(t, 1, job.Attempts)
	require.Contains(t, job.Resource, image)
	require.NoError(t, h.db.Model(&job).Update("retry_at", time.Now().UTC().Add(-time.Minute)).Error)
	h.svc.drainRetired(ctx, store, nil)
	require.False(t, resourceReadable(ctx, h.fileSvc, image))
	var remaining int64
	require.NoError(t, h.db.Model(&repository.SourceCleanup{}).Count(&remaining).Error)
	require.Zero(t, remaining)
}
