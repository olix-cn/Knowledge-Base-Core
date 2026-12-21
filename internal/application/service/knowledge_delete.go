package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/hibiken/asynq"
	"golang.org/x/sync/errgroup"
	"knowledge-base-core/internal/application/service/retriever"
	apperrors "knowledge-base-core/internal/errors"
	"knowledge-base-core/internal/logger"
	"knowledge-base-core/internal/types"
	"knowledge-base-core/internal/types/interfaces"
)

// collectImageURLs extracts unique provider:// image URLs from image_info JSON strings.
func collectImageURLs(ctx context.Context, imageInfos []string) []string {
	seen := make(map[string]struct{})
	var urls []string
	for _, info := range imageInfos {
		if info == "" {
			continue
		}
		var images []*types.ImageInfo
		if err := json.Unmarshal([]byte(info), &images); err != nil {
			logger.Warnf(ctx, "Failed to parse image_info JSON: %v", err)
			continue
		}
		for _, img := range images {
			if img != nil && img.URL != "" {
				if _, exists := seen[img.URL]; !exists {
					seen[img.URL] = struct{}{}
					urls = append(urls, img.URL)
				}
			}
		}
	}
	return urls
}

// Only for permanent deletion: a pending replacement and markdown-only
// attachments may be bound to a document without appearing in its chunks.
// Keep previously checkpointed paths even after their bindings are released.
func collectKnowledgeFiles(
	ctx context.Context, catalog interfaces.ResourceCatalog, documents []*types.Knowledge,
	infos []interfaces.ChunkImageInfo, files map[string][]string,
) (bool, error) {
	images := make(map[string][]string)
	for _, info := range infos {
		images[info.KnowledgeID] = append(images[info.KnowledgeID], info.ImageInfo)
	}
	changed := false
	for _, doc := range documents {
		paths := append(files[doc.ID], collectImageURLs(ctx, images[doc.ID])...)
		paths, err := includeBoundFiles(ctx, catalog, doc.ID, append(paths, doc.FilePath))
		if err != nil {
			return false, err
		}
		if len(paths) > len(files[doc.ID]) {
			files[doc.ID] = paths
			changed = true
		}
	}
	return changed, nil
}

func includeBoundFiles(ctx context.Context, catalog interfaces.ResourceCatalog, id string, paths []string) ([]string, error) {
	if catalog != nil {
		refs, err := catalog.ListKnowledgeFiles(ctx, id)
		if err != nil {
			return nil, err
		}
		paths = append(paths, refs...)
	}
	return uniqueNonEmptyStrings(paths), nil
}

type kbFileStore struct{ backendID, provider string }

// Storage resolution opens a client and checks the bucket. Reuse clients
// within one tenant's deletion attempt, including files from other KBs.
type knowledgeFileCleanup struct {
	tenantID uint64
	catalog  interfaces.ResourceCatalog
	tenants  interfaces.TenantRepository
	resolver interfaces.StorageBackendResolver
	stores   map[kbFileStore]interfaces.FileService
}

func (c *knowledgeFileCleanup) remove(ctx context.Context, files interfaces.FileService, id, path string) error {
	owner := knowledgeResourceOwners(c.catalog, id)
	resource, deletable, err := owner.releaseFile(ctx, c.tenantID, path)
	if err != nil || !deletable {
		return err
	}
	backendID, _, _ := types.ParseStorageBackendPath(path)
	provider := types.ParseProviderScheme(path)
	if resource != nil {
		backendID, provider = resource.StorageBackendID, resource.Provider
	}
	if c.resolver != nil && (backendID != "" || provider != "") {
		key := kbFileStore{backendID, provider}
		files = c.stores[key]
		if files == nil {
			tenant, err := c.tenants.GetTenantByID(ctx, c.tenantID)
			if err != nil {
				return err
			}
			files, _, err = c.resolver.ResolveFileService(ctx, tenant, backendID, provider)
			if err != nil {
				return err
			}
			if c.stores == nil {
				c.stores = make(map[kbFileStore]interfaces.FileService)
			}
			c.stores[key] = files
		}
	}
	err = files.DeleteFile(ctx, path)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, errResourceNotFound) {
		return nil
	}
	return err
}

// knowledgeResourceOwners builds the releaser for a set of knowledge entries
// being deleted. A nil catalog (no resource registry) yields nil, which
// deleteExtractedImages treats as "delete unconditionally", i.e. the behaviour
// from before bindings were tracked.
func knowledgeResourceOwners(catalog interfaces.ResourceCatalog, knowledgeIDs ...string) *resourceReleaser {
	if catalog == nil || len(knowledgeIDs) == 0 {
		return nil
	}
	return &resourceReleaser{catalog: catalog, ownerType: types.ResourceOwnerKnowledge, ownerIDs: knowledgeIDs}
}

// resourceReleaser decides whether a stored file's bytes may be deleted along
// with the domain object that referenced them.
//
// A file can be claimed by more than one owner — an answer saved into the
// knowledge base shares the very blob the chat message still shows, and two
// knowledge entries can share an image. Deleting one owner must drop only that
// owner's claim; the bytes go away when the last claim does.
type resourceReleaser struct {
	catalog   interfaces.ResourceCatalog
	ownerType string
	ownerIDs  []string
}

// Check ownership before changing bindings. Retries may encounter a resource
// already removed by a previous attempt or by its last remaining owner.
func (r *resourceReleaser) releaseFile(
	ctx context.Context, tenantID uint64, path string,
) (*types.StoredResource, bool, error) {
	if _, registered := types.ParseResourcePath(path); !registered || r == nil {
		return nil, true, nil
	}
	resource, err := r.catalog.Resolve(ctx, path)
	if errors.Is(err, errResourceNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if resource == nil || resource.TenantID != tenantID {
		return nil, false, ErrInvalidTenantID
	}
	deletable, err := r.deletable(ctx, path)
	return resource, deletable, err
}

// deletable drops this releaser's claims on ref and reports whether the bytes
// are now unreferenced.
//
// An unreadable binding count keeps the file. The cost of keeping it is an
// orphaned blob that a later delete can still reclaim; the cost of guessing
// wrong the other way is an image vanishing from a conversation or document
// that nobody deleted.
func (r *resourceReleaser) deletable(ctx context.Context, ref string) (bool, error) {
	if r == nil || r.catalog == nil {
		return true, nil
	}
	remaining := int64(-1)
	for _, ownerID := range r.ownerIDs {
		count, err := r.catalog.Release(ctx, ref, r.ownerType, ownerID)
		if err != nil {
			return false, fmt.Errorf("release resource %s from %s %s: %w", ref, r.ownerType, ownerID, err)
		}
		if count >= 0 {
			remaining = count
		}
	}
	// -1 means the reference is not a catalog handle: no claims to account
	// for, so fall back to deleting it as before.
	return remaining <= 0, nil
}

// deleteExtractedImages deletes all extracted image files from storage.
// Standalone function — callable from both knowledgeService and knowledgeBaseService.
// Errors are logged but do not fail the overall deletion.
//
// releaser may be nil, in which case every file is deleted unconditionally.
func deleteExtractedImages(
	ctx context.Context,
	fileSvc interfaces.FileService,
	releaser *resourceReleaser,
	imageURLs []string,
) {
	if len(imageURLs) == 0 {
		return
	}
	logger.Infof(ctx, "Deleting %d extracted images", len(imageURLs))
	for _, url := range imageURLs {
		deletable, err := releaser.deletable(ctx, url)
		if err != nil {
			logger.Warnf(ctx, "Failed to release extracted image: %v", err)
			continue
		}
		if !deletable {
			logger.Infof(ctx, "Keeping extracted image %s: another owner may still reference it", url)
			continue
		}
		if fileSvc != nil {
			if err := fileSvc.DeleteFile(ctx, url); err != nil {
				logger.Errorf(ctx, "Failed to delete extracted image %s: %v", url, err)
			}
		}
	}
}

// DeleteKnowledge deletes a knowledge entry and all related resources
func (s *knowledgeService) DeleteKnowledge(ctx context.Context, id string) error {
	plan, err := s.planKnowledgeDelete(ctx, []string{id})
	if err != nil {
		return err
	}
	return s.executeKnowledgeDelete(plan, true)
}

// cleanupWikiOnKnowledgeDelete handles wiki pages when a source document is deleted.
//
// There are three sources of truth we must keep consistent:
//   - The knowledge row (being soft-deleted right now by the caller)
//   - Wiki pages whose source_refs include this knowledge
//   - Pending/in-flight wiki_ingest tasks that may create *new* pages pointing at it
//
// The function is deliberately best-effort and idempotent:
//   - It writes a tombstone + scrubs pending ingest ops so new pages cannot be
//     born with a stale source_ref (guards (a) queued ingest and (b) ingest
//     tasks mid-LLM call — both consult the tombstone before writing).
//   - It persists a retract task before reconciling existing pages (delete
//     if only source, or strip the source if shared), preserving retry evidence.
//     Crucially we DO NOT gate
//     enqueue on "pages currently exist": in the ingest/delete race the
//     knowledge may have pages that exist only after this function returns
//     (the ingest task fires later and, absent the tombstone, would have
//     created them). The retract handler re-queries ListPagesBySourceRef at
//     run time, so even with an empty PageSlugs it will do the right thing —
//     and at worst it's a cheap no-op.
func (s *knowledgeService) cleanupWikiOnKnowledgeDelete(ctx context.Context, knowledge *types.Knowledge) {
	if err := s.cleanupWikiReferences(ctx, knowledge, s.wikiChunkRefsForKnowledge(ctx, knowledge)); err != nil {
		logger.Warnf(ctx, "wiki cleanup failed: %v", err)
	}
}

func (s *knowledgeService) cleanupWikiReferences(
	ctx context.Context,
	knowledge *types.Knowledge,
	sourceChunkRefs map[string]bool,
) error {
	if knowledge == nil {
		return nil
	}
	kbID := knowledge.KnowledgeBaseID
	knowledgeID := knowledge.ID
	if kbID == "" || knowledgeID == "" {
		return nil
	}

	var cleanupErr error

	// (1) Tombstone + scrub pending ingest — must happen first so any
	// wiki_ingest task that wakes up between here and the retract enqueue
	// below sees "knowledge gone" and bails out.
	if s.redisClient != nil {
		key := WikiDeletedTombstoneKey(kbID, knowledgeID)
		if err := s.redisClient.Set(ctx, key, "1", wikiDeletedTTL).Err(); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
		}
	}
	if s.taskPendingRepo != nil {
		err := s.taskPendingRepo.DeleteByDedupKey(ctx, wikiTaskType, wikiTaskScope, kbID, knowledgeID, WikiOpIngest)
		if err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
		}
	}

	// Pull title/summary from the knowledge itself — do NOT read them from
	// existing wiki pages. In the race window wiki pages may not exist yet,
	// and even when they do their "summary" is the LLM-extracted one which
	// we're about to invalidate anyway. The knowledge row still has the
	// original Title/FileName/Description, which is what the retract prompt
	// actually wants.
	docTitle := knowledge.Title
	if docTitle == "" {
		docTitle = knowledge.FileName
	}
	if docTitle == "" {
		docTitle = knowledgeID
	}
	docSummary := knowledge.Description

	// (2) Immediate reconciliation for pages already present. If ingest
	// hasn't run yet this simply finds nothing; that's fine — see (3).
	pages, err := s.wikiRepo.ListBySourceRef(ctx, kbID, knowledgeID)
	if err != nil {
		logger.Warnf(ctx, "wiki cleanup: failed to list pages by source ref %s: %v", knowledgeID, err)
		return errors.Join(cleanupErr, err)
	}

	// Prefer the on-disk summary if the summary page already exists (it's
	// richer than the raw user-provided description). Leave docSummary
	// untouched otherwise so we still pass something meaningful downstream.
	for _, page := range pages {
		if page.PageType == types.WikiPageTypeSummary && page.Summary != "" {
			docSummary = page.Summary
			break
		}
	}

	// Persist the retract page set before removing source refs. Otherwise an
	// enqueue failure would leave the retry unable to rediscover those pages.
	var pageSlugs, folderIDs []string
	for _, page := range pages {
		if page.PageType != types.WikiPageTypeIndex {
			pageSlugs = append(pageSlugs, page.Slug)
			folderIDs = append(folderIDs, page.FolderID)
		}
	}
	lang := types.LanguageFromContextOrDefault(ctx)
	tenantID, _ := types.TenantIDFromContext(ctx)
	if err := enqueueWikiRetract(ctx, s.task, s.taskPendingRepo, WikiRetractPayload{
		TenantID: tenantID, KnowledgeBaseID: kbID, KnowledgeID: knowledgeID,
		DocTitle: docTitle, DocSummary: docSummary, Language: lang,
		PageSlugs: pageSlugs, FolderIDs: uniqueWikiFolderIDs(folderIDs),
	}); err != nil {
		return errors.Join(cleanupErr, err)
	}

	var deletedSlugs []string
	for _, page := range pages {
		if page.PageType == types.WikiPageTypeIndex {
			continue
		}

		remaining := removeSourceRef(page.SourceRefs, knowledgeID)

		if len(remaining) == 0 {
			if err := s.wikiService.DeletePage(ctx, kbID, page.Slug); err != nil {
				logger.Warnf(ctx, "wiki cleanup: failed to delete page %s: %v", page.Slug, err)
				cleanupErr = errors.Join(cleanupErr, err)
			} else {
				deletedSlugs = append(deletedSlugs, page.Slug)
			}
		} else {
			page.SourceRefs = remaining
			page.ChunkRefs = removeChunkRefs(page.ChunkRefs, sourceChunkRefs)
			if err := s.wikiService.UpdatePageMeta(ctx, page); err != nil {
				logger.Warnf(ctx, "wiki cleanup: failed to update source refs for page %s: %v", page.Slug, err)
				cleanupErr = errors.Join(cleanupErr, err)
			}
		}
	}

	if len(deletedSlugs) > 0 {
		logger.Infof(ctx, "wiki cleanup: deleted %d pages after knowledge %s deletion: %v",
			len(deletedSlugs), knowledgeID, deletedSlugs)
	}

	return cleanupErr
}

func (s *knowledgeService) wikiChunkRefsForKnowledge(ctx context.Context, knowledge *types.Knowledge) map[string]bool {
	if knowledge == nil || s.chunkRepo == nil {
		return nil
	}
	chunks, err := s.chunkRepo.ListAllChunksByKnowledgeID(ctx, knowledge.TenantID, knowledge.ID)
	if err != nil {
		logger.Warnf(ctx, "wiki cleanup: failed to list chunks for knowledge %s: %v", knowledge.ID, err)
		return nil
	}
	refs := make(map[string]bool, len(chunks))
	for _, chunk := range chunks {
		if chunk == nil || chunk.ID == "" {
			continue
		}
		refs[chunk.ID] = true
	}
	return refs
}

// scrubWikiPendingIngest removes queued WikiOpIngest entries for a knowledge
// from task_pending_ops. Used by both the delete path (we're about to
// soft-delete the doc, no point ingesting it) and the reparse path (the
// old chunks are about to vanish, so any pending ingest would either race
// with the cleanup or no-op on an empty chunk set — and the post-process
// task will enqueue a fresh ingest once new chunks land anyway).
//
// Retract entries stay put — delete still needs them to unlink referencing
// pages, and reparse never enqueues retracts for the doc being reparsed.
// We pass op=WikiOpIngest so DeleteByDedupKey filters to the ingest rows
// only.
func (s *knowledgeService) scrubWikiPendingIngest(ctx context.Context, kbID, knowledgeID, reason string) {
	if s.taskPendingRepo == nil || kbID == "" || knowledgeID == "" {
		return
	}
	err := s.taskPendingRepo.DeleteByDedupKey(ctx, wikiTaskType, wikiTaskScope, kbID, knowledgeID, WikiOpIngest)
	if err != nil {
		logger.Warnf(ctx, "wiki %s: failed to scrub pending ingest ops for knowledge %s: %v", reason, knowledgeID, err)
		return
	}
	logger.Infof(ctx, "wiki %s: scrubbed pending ingest ops for knowledge %s", reason, knowledgeID)
}

// prepareWikiForReparse is the reparse counterpart to
// cleanupWikiOnKnowledgeDelete. It aligns reparse with the same "pending
// queue hygiene" the delete path already enforces, without taking any
// destructive action against existing pages.
//
// Why no retract / tombstone here: reparse is not a "K is gone" event, it's
// a "K's contribution is about to be swapped for a new version" event. The
// actual swap happens asynchronously inside mapOneDocument (see its
// oldPageSlugs handling) — that's where we have both the old page set and
// the freshly extracted candidate slugs, which is exactly the information
// the WikiPageModifyUserPrompt needs to do a correct replace-not-append.
//
// So the only thing worth doing synchronously at reparse time is keeping
// the Redis pending list clean so the re-ingest enqueued by
// KnowledgePostProcess doesn't race with a stale ingest op that would
// fire mid-flight against zero chunks.
func (s *knowledgeService) prepareWikiForReparse(ctx context.Context, knowledge *types.Knowledge) {
	if knowledge == nil {
		return
	}
	kbID := knowledge.KnowledgeBaseID
	knowledgeID := knowledge.ID
	if kbID == "" || knowledgeID == "" {
		return
	}
	s.scrubWikiPendingIngest(ctx, kbID, knowledgeID, "reparse")
}

// removeSourceRef removes entries from source_refs that match a knowledge ID.
// Handles both old format ("knowledgeID") and new format ("knowledgeID|title").
func removeSourceRef(refs types.StringArray, knowledgeID string) types.StringArray {
	var result types.StringArray
	for _, ref := range refs {
		if types.WikiSourceRefMatchesKnowledge(ref, knowledgeID) {
			continue
		}
		result = append(result, ref)
	}
	return result
}

func removeChunkRefs(refs types.StringArray, removed map[string]bool) types.StringArray {
	if len(refs) == 0 || len(removed) == 0 {
		return refs
	}
	result := make(types.StringArray, 0, len(refs))
	for _, ref := range refs {
		if removed[ref] {
			continue
		}
		result = append(result, ref)
	}
	return result
}

type knowledgeVectorDeleteGroup struct {
	VectorStoreID    string
	EmbeddingModelID string
	Type             string
	KnowledgeIDs     []string
}

func buildKnowledgeVectorDeleteGroups(
	knowledges []*types.Knowledge,
	knowledgeBases map[string]*types.KnowledgeBase,
) []knowledgeVectorDeleteGroup {
	type groupKey struct {
		VectorStoreID    string
		EmbeddingModelID string
		Type             string
	}

	grouped := make(map[groupKey][]string)
	for _, knowledge := range knowledges {
		if knowledge == nil {
			continue
		}
		var vectorStoreID string
		if kb := knowledgeBases[knowledge.KnowledgeBaseID]; kb != nil && kb.VectorStoreID != nil {
			vectorStoreID = strings.TrimSpace(*kb.VectorStoreID)
		}
		key := groupKey{
			VectorStoreID:    vectorStoreID,
			EmbeddingModelID: knowledge.EmbeddingModelID,
			Type:             knowledge.Type,
		}
		grouped[key] = append(grouped[key], knowledge.ID)
	}

	groups := make([]knowledgeVectorDeleteGroup, 0, len(grouped))
	for key, knowledgeIDs := range grouped {
		groups = append(groups, knowledgeVectorDeleteGroup{
			VectorStoreID:    key.VectorStoreID,
			EmbeddingModelID: key.EmbeddingModelID,
			Type:             key.Type,
			KnowledgeIDs:     knowledgeIDs,
		})
	}
	return groups
}

// DeleteKnowledgeList deletes a knowledge entry and all related resources
func (s *knowledgeService) DeleteKnowledgeList(ctx context.Context, ids []string) error {
	plan, err := s.planKnowledgeDelete(ctx, ids)
	if err != nil {
		return err
	}
	return s.executeKnowledgeDelete(plan, false)
}

func (s *knowledgeService) executeKnowledgeDelete(plan *knowledgeDeletePlan, single bool) error {
	if len(plan.ids) == 0 {
		return nil
	}
	ctx, ids, knowledgeList := plan.ctx, plan.ids, plan.knowledge
	knowledgeBases := plan.kbs
	tenantInfo, _ := types.TenantInfoFromContext(ctx)

	// Mark all as deleting first to prevent async task conflicts.
	// Remember which entries still had queued / in-flight downstream tasks
	// so we can dequeue them in one pass after marking.
	var inFlightIDs []string
	for _, knowledge := range knowledgeList {
		prev := knowledge.ParseStatus
		before := *knowledge
		knowledge.ParseStatus = types.ParseStatusDeleting
		if err := s.repo.UpdateKnowledgeForTransfer(ctx, &before, knowledge); err != nil {
			logger.GetLogger(ctx).WithField("error", err).WithField("knowledge_id", knowledge.ID).
				Errorf("DeleteKnowledgeList failed to mark as deleting")
			return err
		}
		if prev == types.ParseStatusPending || prev == types.ParseStatusProcessing {
			inFlightIDs = append(inFlightIDs, knowledge.ID)
		}
	}
	logger.Infof(ctx, "Marked %d knowledge entries as deleting", len(knowledgeList))

	// Best-effort dequeue of downstream tasks for in-flight entries.
	// Workers also check deletion state; this avoids waking them unnecessarily.
	// The loop is per-knowledge because
	// the inspector only filters by knowledge_id, not by ID set.
	for _, kid := range inFlightIDs {
		s.dequeueKnowledgeTasks(ctx, kid)
	}

	files := make(map[string][]string)
	if _, err := collectKnowledgeFiles(ctx, s.resourceCatalog, knowledgeList, plan.imageInfo, files); err != nil {
		return fmt.Errorf("collect document files: %w", err)
	}

	wg := errgroup.Group{}
	// 2. Delete knowledge embeddings from vector store
	wg.Go(func() error {
		tenantID := types.MustTenantIDFromContext(ctx)
		for _, group := range buildKnowledgeVectorDeleteGroups(knowledgeList, knowledgeBases) {
			// Wiki-only knowledge never had embeddings written to the vector store,
			// and its EmbeddingModelID is intentionally empty. Skip the whole group
			// to avoid the spurious "model ID cannot be empty" failure.
			if strings.TrimSpace(group.EmbeddingModelID) == "" {
				logger.Infof(ctx, "Skipping vector store cleanup for %d knowledge entries without embedding model", len(group.KnowledgeIDs))
				continue
			}

			var vectorStoreID *string
			if group.VectorStoreID != "" {
				storeID := group.VectorStoreID
				vectorStoreID = &storeID
			}
			retrieveEngine, err := retriever.CreateRetrieveEngineForKB(
				ctx, s.retrieveEngine, s.ownership, tenantID, vectorStoreID)
			if err != nil {
				logger.GetLogger(ctx).WithField("error", err).Errorf("DeleteKnowledge delete knowledge embedding failed")
				return err
			}
			embeddingModel, err := s.modelService.GetEmbeddingModel(ctx, group.EmbeddingModelID)
			if err != nil {
				logger.GetLogger(ctx).WithField("error", err).Errorf("DeleteKnowledge get embedding model failed")
				return err
			}
			if err := retrieveEngine.DeleteByKnowledgeIDList(ctx, group.KnowledgeIDs, embeddingModel.GetDimensions(), group.Type); err != nil {
				logger.GetLogger(ctx).
					WithField("error", err).
					Errorf("DeleteKnowledge delete knowledge embedding failed")
				return err
			}
		}
		return nil
	})

	// 3. Clean wiki pages before deleting chunks so cleanup can still identify
	// which chunk_refs belonged to each source document.
	for _, knowledge := range knowledgeList {
		kb := knowledgeBases[knowledge.KnowledgeBaseID]
		if kb != nil && kb.IsWikiEnabled() {
			s.cleanupWikiOnKnowledgeDelete(ctx, knowledge)
		}
	}

	// 4. Delete all chunks associated with this knowledge
	wg.Go(func() error {
		if err := s.chunkRepo.DeleteByKnowledgeList(ctx, tenantInfo.ID, ids); err != nil {
			logger.GetLogger(ctx).WithField("error", err).Errorf("DeleteKnowledge delete chunks failed")
			return err
		}
		return nil
	})

	if err := wg.Wait(); err != nil {
		return err
	}
	for _, knowledgeID := range ids {
		if err := s.repo.DeleteKnowledgeTagRelations(ctx, knowledgeID); err != nil {
			logger.Warnf(ctx, "Failed to delete tag relations for knowledge %s: %v", knowledgeID, err)
		}
	}
	// Keep files available until the row deletion commits, so an earlier
	// cleanup failure cannot leave a live document without its source.
	if err := s.repo.DeleteKnowledgeList(ctx, tenantInfo.ID, ids, files); err != nil {
		return err
	}

	byKB := make(map[string][]*types.Knowledge)
	for _, knowledge := range knowledgeList {
		s.drainDocumentCleanup(ctx, knowledge)
		byKB[knowledge.KnowledgeBaseID] = append(byKB[knowledge.KnowledgeBaseID], knowledge)
	}
	for kbID, knowledges := range byKB {
		// Deleted documents simply drop out of the description aggregation;
		// the refresh recomputes counts and topics from what remains.
		_ = requestKnowledgeBaseProfileRefresh(ctx, s.task, knowledgeBases[kbID], false)
		knowledgeIDs := make([]string, 0, len(knowledges))
		titles := make([]string, 0, len(knowledges))
		for _, knowledge := range knowledges {
			knowledgeIDs = append(knowledgeIDs, knowledge.ID)
			titles = append(titles, knowledge.Title)
		}
		details := map[string]any{"count": len(knowledgeIDs)}
		if len(knowledgeIDs) <= 20 {
			details["knowledge_ids"] = knowledgeIDs
		}
		kbActivityAppendSampleTitles(details, titles...)
		if single {
			knowledge := knowledges[0]
			recordKBActivity(ctx, s.audit, tenantInfo.ID, kbID, types.AuditActionKnowledgeDeleted,
				"knowledge", knowledge.ID, types.AuditOutcomeSuccess,
				map[string]any{"title": knowledge.Title, "type": knowledge.Type})
			continue
		}
		recordKBActivity(ctx, s.audit, tenantInfo.ID, kbID, types.AuditActionKnowledgeBatchDeleted,
			"knowledge", "", types.AuditOutcomeSuccess, details)
	}
	return nil
}

func (s *knowledgeService) cleanupKnowledgeResources(ctx context.Context, knowledge *types.Knowledge) error {
	logger.GetLogger(ctx).Infof("Cleaning knowledge resources before manual update, knowledge ID: %s", knowledge.ID)

	var cleanupErr error

	if knowledge.ParseStatus == types.ManualKnowledgeStatusDraft && knowledge.StorageSize == 0 {
		// Draft without indexed data, skip cleanup.
		return nil
	}

	kb, err := knowledgeWriteKB(ctx, s.kbService, knowledge)
	if err != nil {
		return fmt.Errorf("resolve cleanup knowledge base: %w", err)
	}
	tenantInfo := ctx.Value(types.TenantInfoContextKey).(*types.Tenant)
	if knowledge.EmbeddingModelID != "" {
		retrieveEngine, err := retriever.CreateRetrieveEngineForKB(
			ctx, s.retrieveEngine, s.ownership, tenantInfo.ID, kb.VectorStoreID)
		if err != nil {
			logger.GetLogger(ctx).WithField("error", err).Error("Failed to init retrieve engine during cleanup")
			cleanupErr = errors.Join(cleanupErr, err)
		} else {
			embeddingModel, modelErr := s.modelService.GetEmbeddingModel(ctx, knowledge.EmbeddingModelID)
			if modelErr != nil {
				logger.GetLogger(ctx).WithField("error", modelErr).Error("Failed to get embedding model during cleanup")
				cleanupErr = errors.Join(cleanupErr, modelErr)
			} else {
				if err := retrieveEngine.DeleteByKnowledgeIDList(ctx, []string{knowledge.ID}, embeddingModel.GetDimensions(), knowledge.Type); err != nil {
					logger.GetLogger(ctx).WithField("error", err).Error("Failed to delete manual knowledge index")
					cleanupErr = errors.Join(cleanupErr, err)
				}
			}
		}
	}

	// Collect image URLs before chunks are deleted
	fileSvc := s.resolveFileService(ctx, kb)
	chunkImageInfos, imgErr := s.chunkService.GetRepository().ListImageInfoByKnowledgeIDs(ctx, tenantInfo.ID, []string{knowledge.ID})
	if imgErr != nil {
		logger.GetLogger(ctx).WithField("error", imgErr).Error("Failed to collect image URLs for cleanup")
		cleanupErr = errors.Join(cleanupErr, imgErr)
	}
	var imageInfoStrs []string
	for _, ci := range chunkImageInfos {
		imageInfoStrs = append(imageInfoStrs, ci.ImageInfo)
	}
	// Release only what ImageInfo accounts for. This cleanup runs before the
	// knowledge is re-indexed (manual update, reparse, move with reparse), not
	// before it goes away, and the re-claim in triggerManualProcessing can only
	// succeed while the object is alive: DeleteFile marks the resource deleted,
	// and Bind resolves through a state=active lookup, so the handle could never
	// be re-bound. Unioning in catalog bindings here would therefore delete
	// markdown-only images that the new body still references. The paths that
	// actually remove a knowledge entry do union -- see collectKnowledgeFiles.
	imageURLs := collectImageURLs(ctx, imageInfoStrs)

	if err := s.chunkRepo.DeleteChunksByKnowledgeID(ctx, knowledge.TenantID, knowledge.ID); err != nil {
		logger.GetLogger(ctx).WithField("error", err).Error("Failed to delete manual knowledge chunks")
		cleanupErr = errors.Join(cleanupErr, err)
	}

	// Delete extracted images after chunks are deleted. The claims released
	// here are re-taken by triggerManualProcessing, which always runs after
	// this cleanup and re-binds whatever the new body still references.
	deleteExtractedImages(ctx, fileSvc, knowledgeResourceOwners(s.resourceCatalog, knowledge.ID), imageURLs)

	if knowledge.StorageSize > 0 && cleanupErr == nil {
		released, err := s.repo.ReleaseIndexedStorage(ctx, knowledge)
		if err != nil {
			return err
		}
		if released {
			tenantInfo.StorageUsed = max(int64(0), tenantInfo.StorageUsed-knowledge.StorageSize)
		}
		knowledge.StorageSize = 0
	}

	return cleanupErr
}

// ProcessKnowledgeListDelete handles Asynq knowledge list delete tasks
func (s *knowledgeService) ProcessKnowledgeListDelete(ctx context.Context, t *asynq.Task) error {
	var payload types.KnowledgeListDeletePayload
	if err := json.Unmarshal(t.Payload(), &payload); err != nil {
		logger.Errorf(ctx, "Failed to unmarshal knowledge list delete payload: %v", err)
		return err
	}
	ctx = payload.Initiator.Apply(ctx)
	if payload.Language != "" {
		ctx = context.WithValue(ctx, types.LanguageContextKey, payload.Language)
	}
	taskID, _ := asynq.GetTaskID(ctx)
	ctx = withKBActivityTask(ctx, taskID, kbActivityTrigger(ctx))

	logger.Infof(ctx, "Processing knowledge list delete task for %d knowledge items", len(payload.KnowledgeIDs))

	if payload.TenantID == 0 {
		return fmt.Errorf("invalid delete task tenant: %w", asynq.SkipRetry)
	}
	ids, err := writeResourceIDs(payload.KnowledgeIDs)
	if err != nil {
		return fmt.Errorf("invalid delete task IDs: %w", asynq.SkipRetry)
	}
	if len(ids) == 0 {
		return nil
	}
	ctx = types.WithExecutionTenant(ctx, payload.TenantID)
	kbID := payload.KnowledgeBaseID
	if kbID == "" {
		// Pre-upgrade tasks were admitted by single-KB endpoints but omitted
		// the KB ID. Reconstruct only an unambiguous, same-tenant scope.
		rows, err := s.repo.GetKnowledgeBatch(ctx, payload.TenantID, ids)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for _, row := range rows {
			if row == nil || row.TenantID != payload.TenantID || row.KnowledgeBaseID == "" ||
				(kbID != "" && row.KnowledgeBaseID != kbID) {
				return fmt.Errorf("ambiguous legacy delete scope: %w", asynq.SkipRetry)
			}
			kbID = row.KnowledgeBaseID
		}
	}
	bindings := make(map[string]string, len(ids))
	for _, id := range ids {
		bindings[id] = kbID
	}
	ctx = withKnowledgeCleanup(ctx, payload.TenantID, bindings)
	if err := s.DeleteKnowledgeList(ctx, ids); err != nil {
		var appErr *apperrors.AppError
		if errors.As(err, &appErr) && (appErr.HTTPCode == 403 || appErr.HTTPCode == 400 || appErr.HTTPCode == 409) {
			return fmt.Errorf("invalid delete task scope: %v: %w", err, asynq.SkipRetry)
		}
		return err
	}

	logger.Infof(ctx, "Successfully deleted %d knowledge items", len(payload.KnowledgeIDs))
	return nil
}
