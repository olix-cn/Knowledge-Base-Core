package repository

import (
	"context"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"knowledge-base-core/internal/types"
)

const customAgentsTestDDL = `
CREATE TABLE IF NOT EXISTS custom_agents (
    id VARCHAR(36) NOT NULL,
    name VARCHAR(255) NOT NULL,
    description TEXT,
    avatar VARCHAR(64),
    is_builtin BOOLEAN NOT NULL DEFAULT 0,
    tenant_id INTEGER NOT NULL,
    created_by VARCHAR(36),
    config TEXT NOT NULL DEFAULT '{}',
    created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated_at DATETIME DEFAULT CURRENT_TIMESTAMP,
    deleted_at DATETIME,
    PRIMARY KEY (id, tenant_id)
);
`

func setupModelUsageTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupKBTestDB(t)
	require.NoError(t, db.Exec(customAgentsTestDDL).Error)
	return db
}

func TestCountByModelID_KnowledgeBase(t *testing.T) {
	ctx := context.Background()
	db := setupModelUsageTestDB(t)
	repo := NewKnowledgeBaseRepository(db)
	modelID := "embed-model-1"

	kb := makeKB(nil)
	kb.EmbeddingModelID = modelID
	require.NoError(t, db.Create(kb).Error)

	count, err := repo.CountByModelID(ctx, 1, modelID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)

	count, err = repo.CountByModelID(ctx, 1, "other-model")
	require.NoError(t, err)
	assert.Equal(t, int64(0), count)

	kb2 := makeKB(nil)
	kb2.ID = uuid.New().String()
	kb2.VLMConfig = types.VLMConfig{Enabled: true, ModelID: modelID}
	require.NoError(t, db.Create(kb2).Error)

	count, err = repo.CountByModelID(ctx, 1, modelID)
	require.NoError(t, err)
	assert.Equal(t, int64(2), count)

	require.NoError(t, db.Delete(kb2).Error)
	count, err = repo.CountByModelID(ctx, 1, modelID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
}

func TestQuestionModelUsageBlocksDeletionUntilUnbound(t *testing.T) {
	ctx := context.Background()
	db := setupModelUsageTestDB(t)
	repo := NewKnowledgeBaseRepository(db)
	kb := makeKB(nil)
	kb.QuestionGenerationConfig = &types.QuestionGenerationConfig{Enabled: false, ModelID: "questions"}
	require.NoError(t, db.Create(kb).Error)
	count, err := repo.CountByModelID(ctx, 1, "questions")
	require.NoError(t, err)
	require.Equal(t, int64(1), count)
	usages, err := repo.ListModelUsages(ctx, 1, "questions")
	require.NoError(t, err)
	require.Len(t, usages, 1)
	require.Equal(t, []types.ModelUsageBinding{types.ModelUsageBindingQuestionModel}, usages[0].Bindings)
	kb.SummaryModelID = "questions"
	require.NoError(t, db.Save(kb).Error)
	count, err = repo.CountByModelID(ctx, 1, "questions")
	require.NoError(t, err)
	require.Equal(t, int64(1), count, "one KB can reference a model in several roles")
	require.NoError(t, db.Delete(kb).Error)
	count, err = repo.CountByModelID(ctx, 1, "questions")
	require.NoError(t, err)
	require.Zero(t, count)
	usages, err = repo.ListModelUsages(ctx, 1, "questions")
	require.NoError(t, err)
	require.Empty(t, usages)
}

func TestProfileModelUsageBlocksDeletionUntilUnbound(t *testing.T) {
	ctx := context.Background()
	db := setupModelUsageTestDB(t)
	repo := NewKnowledgeBaseRepository(db)
	kb := makeKB(nil)
	kb.ProfileConfig = &types.KnowledgeBaseProfileConfig{ModelID: "profile-only"}
	require.NoError(t, db.Create(kb).Error)

	count, err := repo.CountByModelID(ctx, 1, "profile-only")
	require.NoError(t, err)
	require.Equal(t, int64(1), count)
	usages, err := repo.ListModelUsages(ctx, 1, "profile-only")
	require.NoError(t, err)
	require.Len(t, usages, 1)
	require.Equal(t, []types.ModelUsageBinding{types.ModelUsageBindingProfileModel}, usages[0].Bindings)

	kb.ProfileConfig.ModelID = ""
	require.NoError(t, db.Save(kb).Error)
	count, err = repo.CountByModelID(ctx, 1, "profile-only")
	require.NoError(t, err)
	require.Zero(t, count)
}

func TestListModelUsages_KnowledgeBase(t *testing.T) {
	ctx := context.Background()
	db := setupModelUsageTestDB(t)
	repo := NewKnowledgeBaseRepository(db)
	modelID := "all-kb-bindings"

	allBindings := makeKB(nil)
	allBindings.Name = "Zulu KB"
	allBindings.EmbeddingModelID = modelID
	allBindings.SummaryModelID = modelID
	allBindings.ImageProcessingConfig = types.ImageProcessingConfig{ModelID: modelID}
	allBindings.VLMConfig = types.VLMConfig{Enabled: true, ModelID: modelID}
	allBindings.ASRConfig = types.ASRConfig{Enabled: true, ModelID: modelID}
	allBindings.WikiConfig = &types.WikiConfig{SynthesisModelID: modelID}
	allBindings.AutoTagConfig = &types.AutoTagConfig{Enabled: true, ModelID: modelID}
	require.NoError(t, db.Create(allBindings).Error)

	vlmOnly := makeKB(nil)
	vlmOnly.Name = "Alpha KB"
	vlmOnly.VLMConfig = types.VLMConfig{Enabled: true, ModelID: modelID}
	require.NoError(t, db.Create(vlmOnly).Error)

	otherTenant := makeKB(nil)
	otherTenant.Name = "Other tenant"
	otherTenant.TenantID = 2
	otherTenant.EmbeddingModelID = modelID
	require.NoError(t, db.Create(otherTenant).Error)

	deleted := makeKB(nil)
	deleted.Name = "Deleted KB"
	deleted.EmbeddingModelID = modelID
	require.NoError(t, db.Create(deleted).Error)
	require.NoError(t, db.Delete(deleted).Error)

	usages, err := repo.ListModelUsages(ctx, 1, modelID)
	require.NoError(t, err)
	require.Len(t, usages, 2)
	assert.Equal(t, "Alpha KB", usages[0].Name)
	assert.Equal(t, []types.ModelUsageBinding{types.ModelUsageBindingVLMModel}, usages[0].Bindings)
	assert.Equal(t, "Zulu KB", usages[1].Name)
	assert.Equal(t, []types.ModelUsageBinding{
		types.ModelUsageBindingEmbeddingModel,
		types.ModelUsageBindingSummaryModel,
		types.ModelUsageBindingImageProcessingModel,
		types.ModelUsageBindingVLMModel,
		types.ModelUsageBindingASRModel,
		types.ModelUsageBindingWikiSynthesisModel,
		types.ModelUsageBindingAutoTagModel,
	}, usages[1].Bindings)
}

func TestCountByModelID_KnowledgeBaseAutoTag(t *testing.T) {
	ctx := context.Background()
	db := setupModelUsageTestDB(t)
	repo := NewKnowledgeBaseRepository(db)
	modelID := "auto-tag-model"

	kb := makeKB(nil)
	kb.AutoTagConfig = &types.AutoTagConfig{Enabled: true, ModelID: modelID}
	require.NoError(t, db.Create(kb).Error)

	count, err := repo.CountByModelID(ctx, 1, modelID)
	require.NoError(t, err)
	assert.Equal(t, int64(1), count)
}

func TestListModelUsages_KnowledgeBaseRespectsLimit(t *testing.T) {
	ctx := context.Background()
	db := setupModelUsageTestDB(t)
	repo := NewKnowledgeBaseRepository(db)
	modelID := "shared-embed"

	for i := 0; i < types.ModelUsageListLimit+3; i++ {
		kb := makeKB(nil)
		kb.Name = fmt.Sprintf("KB %03d", i)
		kb.EmbeddingModelID = modelID
		require.NoError(t, db.Create(kb).Error)
	}

	usages, err := repo.ListModelUsages(ctx, 1, modelID)
	require.NoError(t, err)
	require.Len(t, usages, types.ModelUsageListLimit)
	assert.Equal(t, "KB 000", usages[0].Name)

	count, err := repo.CountByModelID(ctx, 1, modelID)
	require.NoError(t, err)
	assert.Equal(t, int64(types.ModelUsageListLimit+3), count)
}
