package repository

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"knowledge-base-core/internal/types"
)

// knowledgeBasesTestDDL mirrors the `knowledge_bases` section of
// migrations/sqlite/000000_init.up.sql. We inline the DDL here instead of
// using GORM AutoMigrate because KnowledgeBase carries fields tagged with
// `type:jsonb`, which AutoMigrate does not map cleanly onto SQLite.
const knowledgeBasesTestDDL = `
CREATE TABLE IF NOT EXISTS knowledge_bases (
    profile_config TEXT,
    generated_profile TEXT,
    id VARCHAR(36) PRIMARY KEY,
    name VARCHAR(255) NOT NULL,
    description TEXT,
    tenant_id INTEGER NOT NULL,
    type VARCHAR(32) NOT NULL DEFAULT 'document',
    chunking_config TEXT NOT NULL DEFAULT '{}',
    image_processing_config TEXT NOT NULL DEFAULT '{}',
    embedding_model_id VARCHAR(64) NOT NULL,
    summary_model_id VARCHAR(64) NOT NULL,
    cos_config TEXT NOT NULL DEFAULT '{}',
    storage_provider_config TEXT DEFAULT NULL,
    vlm_config TEXT NOT NULL DEFAULT '{}',
    extract_config TEXT NULL DEFAULT NULL,
    faq_config TEXT,
    question_generation_config TEXT NULL,
    auto_tag_config TEXT NULL,
    is_temporary BOOLEAN NOT NULL DEFAULT 0,
    is_pinned INTEGER NOT NULL DEFAULT 0,
    pinned_at DATETIME NULL,
    asr_config TEXT,
    vector_store_id VARCHAR(36),
    storage_backend_id VARCHAR(36),
    wiki_config TEXT,
    indexing_strategy TEXT,
    creator_id VARCHAR(36),
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    deleted_at DATETIME
);
`

// setupKBTestDB creates an in-memory SQLite database containing the
// knowledge_bases table with the vector_store_id column included, so that
// tests can exercise the GORM behavior of the VectorStoreID field.
func setupKBTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec(knowledgeBasesTestDDL).Error)
	require.NoError(t, db.Exec(knowledgesTestDDL).Error)
	require.NoError(t, db.AutoMigrate(&types.TaskPendingOp{}, &SourceCleanup{}, &SourceOperation{}))
	return db
}

// makeKB builds a minimal KnowledgeBase suitable for insert. Only the columns
// required by the schema above and any field we explicitly care about are set;
// the rest are left at their Go zero values and serialize to "{}" via their
// custom JSON valuers.
func makeKB(vectorStoreID *string) *types.KnowledgeBase {
	return &types.KnowledgeBase{
		ID:               uuid.New().String(),
		Name:             "test-kb",
		TenantID:         1,
		EmbeddingModelID: "test-embed",
		SummaryModelID:   "test-summary",
		VectorStoreID:    vectorStoreID,
	}
}

func kbStrPtr(s string) *string { return &s }

// reloadKB fetches the KnowledgeBase back from the database using its ID.
func reloadKB(t *testing.T, db *gorm.DB, id string) types.KnowledgeBase {
	t.Helper()
	var got types.KnowledgeBase
	require.NoError(t, db.First(&got, "id = ?", id).Error)
	return got
}

// A full settings update must leave the create-only vector store binding alone.
func TestKnowledgeBase_VectorStoreID_Save_Immutable(t *testing.T) {
	db := setupKBTestDB(t)

	original := makeKB(kbStrPtr("store-A"))
	require.NoError(t, db.Create(original).Error)

	// Attempt to overwrite through the repository update path.
	mutated := *original
	mutated.Name = "updated-name"
	mutated.VectorStoreID = kbStrPtr("store-B")
	require.NoError(t, NewKnowledgeBaseRepository(db).UpdateKnowledgeBase(t.Context(), &mutated))

	reloaded := reloadKB(t, db, original.ID)

	// Non-immutable fields must update.
	assert.Equal(t, "updated-name", reloaded.Name)

	// Immutable field must NOT update.
	require.NotNil(t, reloaded.VectorStoreID, "VectorStoreID must remain set to the original value")
	assert.Equal(t, "store-A", *reloaded.VectorStoreID,
		"settings must not overwrite vector_store_id (enforced by GORM `<-:create` tag)")
}

// TestKnowledgeBase_VectorStoreID_Updates_Immutable verifies that
// db.Updates(struct{...}) also honors `<-:create` and silently ignores the
// vector_store_id column.
func TestKnowledgeBase_VectorStoreID_Updates_Immutable(t *testing.T) {
	db := setupKBTestDB(t)

	original := makeKB(kbStrPtr("store-A"))
	require.NoError(t, db.Create(original).Error)

	// Partial struct update that includes vector_store_id must not take effect.
	err := db.Model(&types.KnowledgeBase{}).
		Where("id = ?", original.ID).
		Updates(types.KnowledgeBase{
			Name:          "updated-name",
			VectorStoreID: kbStrPtr("store-B"),
		}).Error
	require.NoError(t, err)

	reloaded := reloadKB(t, db, original.ID)

	assert.Equal(t, "updated-name", reloaded.Name)
	require.NotNil(t, reloaded.VectorStoreID)
	assert.Equal(t, "store-A", *reloaded.VectorStoreID,
		"db.Updates must not overwrite vector_store_id (enforced by GORM `<-:create` tag)")
}

// TestKnowledgeBase_VectorStoreID_Select_StillImmutable verifies that even
// an explicit Select("vector_store_id").Updates(...) does NOT bypass the
// `<-:create` tag. GORM's `<-:create` is strict: it withholds write
// permission from every UPDATE path, including selective updates. This is
// a stronger guarantee than a typical "column is protected unless you
// opt in" scheme.
//
// The implication for Phase 4 (cross-store migration) is that ORM-level
// updates cannot move bindings. Migration code must use raw SQL (db.Exec)
// — see TestKnowledgeBase_VectorStoreID_RawSQL_EscapeHatch below.
func TestKnowledgeBase_VectorStoreID_Select_StillImmutable(t *testing.T) {
	db := setupKBTestDB(t)

	original := makeKB(kbStrPtr("store-A"))
	require.NoError(t, db.Create(original).Error)

	err := db.Model(&types.KnowledgeBase{}).
		Where("id = ?", original.ID).
		Select("vector_store_id").
		Updates(map[string]interface{}{"vector_store_id": "store-B"}).Error
	require.NoError(t, err)

	reloaded := reloadKB(t, db, original.ID)
	require.NotNil(t, reloaded.VectorStoreID)
	assert.Equal(t, "store-A", *reloaded.VectorStoreID,
		"Select(\"vector_store_id\").Updates must NOT bypass <-:create; ORM is fully locked")
}

// TestKnowledgeBase_VectorStoreID_RawSQL_EscapeHatch documents that raw
// SQL UPDATE bypasses the GORM tag system entirely, as expected. Phase 4
// cross-store migration is the only sanctioned caller of this path, and
// it must do so through a dedicated, narrowly-scoped repository method
// rather than through general Save/Updates/Select flows.
func TestKnowledgeBase_VectorStoreID_RawSQL_EscapeHatch(t *testing.T) {
	db := setupKBTestDB(t)

	original := makeKB(kbStrPtr("store-A"))
	require.NoError(t, db.Create(original).Error)

	require.NoError(t,
		db.Exec("UPDATE knowledge_bases SET vector_store_id = ? WHERE id = ?",
			"store-B", original.ID).Error)

	reloaded := reloadKB(t, db, original.ID)
	require.NotNil(t, reloaded.VectorStoreID)
	assert.Equal(t, "store-B", *reloaded.VectorStoreID,
		"raw SQL UPDATE bypasses GORM tags; Phase 4 migration must use this path through a dedicated method")
}

// TestKnowledgeBase_VectorStoreID_Roundtrip_Nil verifies that a nil
// VectorStoreID is persisted as SQL NULL and loaded back as nil.
func TestKnowledgeBase_VectorStoreID_Roundtrip_Nil(t *testing.T) {
	db := setupKBTestDB(t)

	original := makeKB(nil)
	require.NoError(t, db.Create(original).Error)

	reloaded := reloadKB(t, db, original.ID)
	assert.Nil(t, reloaded.VectorStoreID,
		"nil VectorStoreID must round-trip through the database as nil")

	// Extra assurance: column is actually NULL, not an empty string.
	var nullCount int64
	require.NoError(t,
		db.Table("knowledge_bases").
			Where("id = ? AND vector_store_id IS NULL", original.ID).
			Count(&nullCount).Error)
	assert.Equal(t, int64(1), nullCount, "nil must be stored as SQL NULL")
}

// TestKnowledgeBase_VectorStoreID_Roundtrip_Value verifies that a non-nil
// VectorStoreID is persisted and loaded back with the same value.
func TestKnowledgeBase_VectorStoreID_Roundtrip_Value(t *testing.T) {
	db := setupKBTestDB(t)

	original := makeKB(kbStrPtr("store-uuid-42"))
	require.NoError(t, db.Create(original).Error)

	reloaded := reloadKB(t, db, original.ID)
	require.NotNil(t, reloaded.VectorStoreID)
	assert.Equal(t, "store-uuid-42", *reloaded.VectorStoreID)
}

func TestDeletedKBHoldsVectorDependenciesUntilCleanup(t *testing.T) {
	db := setupKBTestDB(t)
	repo := NewKnowledgeBaseRepository(db)
	ctx := t.Context()
	kb := makeKB(kbStrPtr("store-A"))
	require.NoError(t, db.Create(kb).Error)
	doc := &types.Knowledge{ID: "doc", TenantID: kb.TenantID, KnowledgeBaseID: kb.ID, EmbeddingModelID: "doc-embed"}
	require.NoError(t, db.Omit("custom_metadata").Create(doc).Error)
	payload := types.KBDeletePayload{TenantID: kb.TenantID, KnowledgeBaseID: kb.ID, VectorStoreID: kb.VectorStoreID}
	require.NoError(t, repo.DeleteKnowledgeBase(ctx, payload))
	require.ErrorIs(t, repo.UpdateKnowledgeBase(ctx, kb), ErrKnowledgeBaseNotFound)
	require.ErrorIs(t, repo.DeleteKnowledgeBase(ctx, payload), ErrKnowledgeBaseNotFound)

	check := func(want int64) {
		t.Helper()
		stores, err := repo.CountByVectorStoreID(ctx, nil, kb.TenantID, *kb.VectorStoreID)
		require.NoError(t, err)
		require.Equal(t, want, stores)
		models, err := repo.CountByModelID(ctx, kb.TenantID, kb.EmbeddingModelID)
		require.NoError(t, err)
		require.Equal(t, want, models)
		usages, err := repo.ListModelUsages(ctx, kb.TenantID, kb.EmbeddingModelID)
		require.NoError(t, err)
		require.Len(t, usages, int(want))
	}
	check(1)
	count, err := repo.CountByModelID(ctx, kb.TenantID, kb.SummaryModelID)
	require.NoError(t, err)
	require.Zero(t, count)
	count, err = repo.CountByModelID(ctx, kb.TenantID, doc.EmbeddingModelID)
	require.NoError(t, err)
	require.Equal(t, int64(1), count)
	require.NoError(t, db.Delete(doc).Error)
	count, err = repo.CountByModelID(ctx, kb.TenantID, doc.EmbeddingModelID)
	require.NoError(t, err)
	require.Zero(t, count)
	job := &SourceCleanup{ID: "retired", TenantID: kb.TenantID, KBID: kb.ID, Kind: "vectors", ModelID: kb.EmbeddingModelID}
	require.NoError(t, db.Create(job).Error)
	require.NoError(t, db.Where("scope_id = ?", kb.ID).Delete(&types.TaskPendingOp{}).Error)
	check(1)
	require.NoError(t, db.Model(job).Update("model_id", "previous-embed").Error)
	oldModels, err := repo.ListModelUsages(ctx, kb.TenantID, "previous-embed")
	require.NoError(t, err)
	require.Len(t, oldModels, 1)
	require.Equal(t, []types.ModelUsageBinding{types.ModelUsageBindingEmbeddingModel}, oldModels[0].Bindings)
	require.NoError(t, db.Delete(job).Error)
	check(0)
}

// Check tenant isolation, completed soft deletes and empty-string store IDs.
func TestCountByVectorStoreID(t *testing.T) {
	db := setupKBTestDB(t)
	repo := &knowledgeBaseRepository{db: db}
	ctx := t.Context()

	// Tenant 1: two active rows bound to store-A, one row bound to store-B.
	kbA1 := makeKB(kbStrPtr("store-A"))
	kbA2 := makeKB(kbStrPtr("store-A"))
	kbB := makeKB(kbStrPtr("store-B"))
	require.NoError(t, db.Create(kbA1).Error)
	require.NoError(t, db.Create(kbA2).Error)
	require.NoError(t, db.Create(kbB).Error)

	// Tenant 2: one row bound to store-A (must not count for tenant 1).
	kbCross := makeKB(kbStrPtr("store-A"))
	kbCross.TenantID = 2
	require.NoError(t, db.Create(kbCross).Error)

	// A soft-deleted row without pending cleanup must not count.
	kbDeleted := makeKB(kbStrPtr("store-A"))
	require.NoError(t, db.Create(kbDeleted).Error)
	require.NoError(t, db.Delete(kbDeleted).Error)

	// Row with empty-string vector_store_id (regression — sqlite quirk).
	kbEmpty := makeKB(kbStrPtr(""))
	require.NoError(t, db.Create(kbEmpty).Error)

	t.Run("nil db handle uses default", func(t *testing.T) {
		count, err := repo.CountByVectorStoreID(ctx, nil, 1, "store-A")
		require.NoError(t, err)
		assert.Equal(t, int64(2), count, "tenant 1 has 2 active KBs on store-A")
	})

	t.Run("explicit db handle works the same", func(t *testing.T) {
		count, err := repo.CountByVectorStoreID(ctx, db, 1, "store-A")
		require.NoError(t, err)
		assert.Equal(t, int64(2), count)
	})

	t.Run("different store id", func(t *testing.T) {
		count, err := repo.CountByVectorStoreID(ctx, nil, 1, "store-B")
		require.NoError(t, err)
		assert.Equal(t, int64(1), count)
	})

	t.Run("unknown store id returns zero", func(t *testing.T) {
		count, err := repo.CountByVectorStoreID(ctx, nil, 1, "store-XYZ")
		require.NoError(t, err)
		assert.Equal(t, int64(0), count)
	})

	t.Run("different tenant", func(t *testing.T) {
		count, err := repo.CountByVectorStoreID(ctx, nil, 2, "store-A")
		require.NoError(t, err)
		assert.Equal(t, int64(1), count)
	})

	t.Run("non-empty lookup does not match empty-string rows", func(t *testing.T) {
		count, err := repo.CountByVectorStoreID(ctx, nil, 1, "")
		require.NoError(t, err)
		// Only the empty-string-vsid row matches "" exactly (SQLite quirk —
		// "" is not NULL). The non-empty rows do not.
		assert.Equal(t, int64(1), count, "empty-string lookup matches only the empty row")
	})

	t.Run("shared tx handle returns same result twice", func(t *testing.T) {
		err := db.Transaction(func(tx *gorm.DB) error {
			c1, err := repo.CountByVectorStoreID(ctx, tx, 1, "store-A")
			if err != nil {
				return err
			}
			c2, err := repo.CountByVectorStoreID(ctx, tx, 1, "store-A")
			if err != nil {
				return err
			}
			assert.Equal(t, c1, c2, "two reads within the same tx must agree")
			assert.Equal(t, int64(2), c1)
			return nil
		})
		require.NoError(t, err)
	})
}
