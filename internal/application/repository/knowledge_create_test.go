package repository

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"knowledge-base-core/internal/types"
)

func TestCreateKnowledgeDefaultsCustomMetadataToEmptyObject(t *testing.T) {
	dsn := "file:" + uuid.New().String() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&types.KnowledgeBase{}, &types.Knowledge{}, &SourceOperation{}))
	kb := &types.KnowledgeBase{ID: "kb-1", TenantID: 1}
	require.NoError(t, db.Create(kb).Error)

	repo := NewKnowledgeRepository(db)
	knowledge := &types.Knowledge{
		TenantID:        1,
		KnowledgeBaseID: "kb-1",
		Type:            "file",
		Title:           "document.txt",
		ParseStatus:     types.ParseStatusPending,
		EnableStatus:    "disabled",
	}

	require.NoError(t, repo.CreateKnowledge(context.Background(), knowledge))
	require.JSONEq(t, `{}`, string(knowledge.CustomMetadata))

	persisted, err := repo.GetKnowledgeByID(context.Background(), knowledge.TenantID, knowledge.ID)
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(persisted.CustomMetadata))

	ctx := t.Context()
	store := NewSourceOperations(db)
	op := &SourceOperation{ID: "replace", TenantID: kb.TenantID, KBID: kb.ID, KnowledgeID: knowledge.ID, Status: "accepted"}
	_, err = store.Start(ctx, op)
	require.NoError(t, err)
	require.NoError(t, repo.DeleteKnowledge(ctx, knowledge.TenantID, knowledge.ID))
	cancelled, err := store.Get(ctx, kb.TenantID, op.CallerID, op.ID)
	require.NoError(t, err)
	require.Equal(t, "cancelled", cancelled.Status)
	_, err = store.Start(ctx, op)
	require.ErrorIs(t, err, ErrKnowledgeNotFound)
	require.ErrorIs(t, repo.UpdateKnowledge(ctx, persisted), ErrKnowledgeNotFound)
	require.ErrorIs(t, repo.UpdateKnowledgeBatch(ctx, []*types.Knowledge{persisted}), ErrKnowledgeNotFound)
	require.NoError(t, db.Delete(kb).Error)
	require.ErrorIs(t, repo.UpdateKnowledge(ctx, persisted), ErrKnowledgeBaseNotFound)
	late := &types.Knowledge{TenantID: kb.TenantID, KnowledgeBaseID: kb.ID}
	require.ErrorIs(t, repo.CreateKnowledge(ctx, late), ErrKnowledgeBaseNotFound)
	values := map[string]any{"parse_status": types.ParseStatusProcessing}
	updated, err := repo.UpdateSourceVersion(ctx, persisted, values)
	require.ErrorIs(t, err, ErrKnowledgeBaseNotFound)
	require.False(t, updated)
	require.ErrorIs(t, repo.PublishChunks(ctx, persisted, values, nil, nil, 0), ErrKnowledgeBaseNotFound)
}

func TestLateIndexSaveCannotRestoreRetiredSource(t *testing.T) {
	db := setupKBTestDB(t)
	kb := makeKB(nil)
	require.NoError(t, db.Create(kb).Error)
	require.NoError(t, db.Omit("custom_metadata").Create(&types.Knowledge{
		ID: "doc", KnowledgeBaseID: kb.ID, TenantID: kb.TenantID, FilePath: "original.pdf",
	}).Error)
	ctx := t.Context()
	repo := NewKnowledgeRepository(db)
	doc, err := repo.GetKnowledgeByID(ctx, kb.TenantID, "doc")
	require.NoError(t, err)
	require.NoError(t, repo.PublishChunks(ctx, doc, map[string]any{"file_path": "new.pdf"}, nil, nil, 0))
	require.ErrorIs(t, repo.UpdateKnowledge(ctx, doc), ErrKnowledgeNotFound)
	doc.StorageSize = 13
	require.ErrorIs(t, repo.UpdateIndexedKnowledge(ctx, doc, 0), ErrKnowledgeNotFound)
	current, err := repo.GetKnowledgeByID(ctx, kb.TenantID, doc.ID)
	require.NoError(t, err)
	require.Equal(t, "new.pdf", current.FilePath)
	require.Zero(t, current.StorageSize)
}

func TestIndexedKnowledgeAccountingRollsBackAndReleasesOnce(t *testing.T) {
	db := setupKBTestDB(t)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}))
	kb := makeKB(nil)
	require.NoError(t, db.Create(kb).Error)
	require.NoError(t, db.Create(&types.Tenant{ID: kb.TenantID, Name: "tenant", StorageUsed: 7, StorageQuota: 20}).Error)
	require.NoError(t, db.Omit("custom_metadata").Create(&types.Knowledge{
		ID: "doc", KnowledgeBaseID: kb.ID, TenantID: kb.TenantID, Title: "before",
	}).Error)
	repo := NewKnowledgeRepository(db)
	ctx := t.Context()
	doc, err := repo.GetKnowledgeByID(ctx, kb.TenantID, "doc")
	require.NoError(t, err)
	stale := *doc
	doc.Title, doc.StorageSize = "indexed", 14
	require.Error(t, repo.UpdateIndexedKnowledge(ctx, doc, 0))
	saved, err := repo.GetKnowledgeByID(ctx, kb.TenantID, doc.ID)
	require.NoError(t, err)
	require.Equal(t, "before", saved.Title)
	require.Zero(t, saved.StorageSize)

	doc.StorageSize = 13
	require.NoError(t, repo.UpdateIndexedKnowledge(ctx, doc, 0))
	require.ErrorIs(t, repo.UpdateIndexedKnowledge(ctx, doc, 0), ErrChunkRevisionConflict)
	require.NoError(t, repo.UpdateKnowledge(ctx, &stale))
	saved, err = repo.GetKnowledgeByID(ctx, kb.TenantID, doc.ID)
	require.NoError(t, err)
	require.EqualValues(t, 13, saved.StorageSize)
	var tenant types.Tenant
	require.NoError(t, db.First(&tenant, kb.TenantID).Error)
	require.EqualValues(t, 20, tenant.StorageUsed)

	require.NoError(t, db.Delete(kb).Error)
	require.ErrorIs(t, repo.UpdateIndexedKnowledge(ctx, doc, 13), ErrKnowledgeBaseNotFound)
	require.NoError(t, repo.DeleteKnowledgeList(ctx, kb.TenantID, []string{doc.ID, doc.ID}, nil))
	require.NoError(t, repo.DeleteKnowledge(ctx, kb.TenantID, doc.ID))
	require.NoError(t, db.First(&tenant, kb.TenantID).Error)
	require.EqualValues(t, 7, tenant.StorageUsed)
}

func TestConcurrentIndexSaveAndDeletesReleaseOnlyTheDocumentCharge(t *testing.T) {
	db := setupKnowledgeTestDB(t)
	require.NoError(t, db.AutoMigrate(&types.Tenant{}, &SourceOperation{}))
	id := insertProcessingKnowledge(t, db)
	require.NoError(t, db.Model(&types.Knowledge{}).Where("id = ?", id).Update("storage_size", 3).Error)
	require.NoError(t, db.Create(&types.Tenant{ID: 1, Name: "tenant", StorageUsed: 10}).Error)
	ctx := t.Context()
	repo := NewKnowledgeRepository(db)
	doc, err := repo.GetKnowledgeByID(ctx, 1, id)
	require.NoError(t, err)
	doc.StorageSize = 9

	start := make(chan struct{})
	saved := make(chan error, 1)
	deleted := make(chan error, 2)
	go func() {
		<-start
		saved <- repo.UpdateIndexedKnowledge(ctx, doc, 3)
	}()
	for range 2 {
		go func() {
			<-start
			deleted <- repo.DeleteKnowledgeList(ctx, 1, []string{id}, nil)
		}()
	}
	close(start)
	if err := <-saved; err != nil {
		require.ErrorIs(t, err, ErrKnowledgeNotFound)
	}
	require.NoError(t, <-deleted)
	require.NoError(t, <-deleted)
	_, err = repo.GetKnowledgeByID(ctx, 1, id)
	require.ErrorIs(t, err, ErrKnowledgeNotFound)
	var tenant types.Tenant
	require.NoError(t, db.First(&tenant, 1).Error)
	require.EqualValues(t, 7, tenant.StorageUsed)
}
