package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"knowledge-base-core/internal/types"
)

func TestSourceOperationAndUsageMigrations(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	run := func(file string) {
		body, err := os.ReadFile("../../../migrations/sqlite/" + file + ".sql")
		require.NoError(t, err)
		require.NoError(t, db.Exec(string(body)).Error)
	}
	run("000054_kb_token_usage.up")
	run("000055_source_operations.up")
	run("000056_source_cleanup_dead_letter.up")
	require.NoError(t, db.Exec(knowledgeBasesTestDDL).Error)
	require.NoError(t, db.Create(&types.KnowledgeBase{ID: "kb", TenantID: 7}).Error)
	require.NoError(t, db.Exec(knowledgesTestDDL).Error)
	require.NoError(t, db.Omit("custom_metadata").Create(&types.Knowledge{ID: "k", TenantID: 7, KnowledgeBaseID: "kb"}).Error)
	ctx := context.Background()
	store := NewSourceOperations(db)
	op := SourceOperation{ID: "v1", TenantID: 7, KBID: "kb", KnowledgeID: "k", CallerID: 9, RequestKey: "request", Digest: "abc", Status: "accepted"}
	fresh, err := store.Start(ctx, &op)
	require.NoError(t, err)
	require.True(t, fresh)
	replay := op
	replay.ID = "v2"
	replay.Digest = "different"
	fresh, err = store.Start(ctx, &replay)
	require.NoError(t, err)
	require.False(t, fresh)
	require.Equal(t, "v1", replay.ID)
	require.Equal(t, "abc", replay.Digest)
	_, err = store.Get(ctx, 7, 8, "v1")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = store.Get(ctx, 8, 9, "v1")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	k := &types.Knowledge{ID: "k", TenantID: 7, KnowledgeBaseID: "kb", FilePath: "old", EmbeddingModelID: "model", Metadata: types.JSON(`{"_pending_source_version":"v1"}`)}
	values := map[string]any{"file_path": "new", "parse_status": "processing"}
	require.NoError(t, updateSourceOperation(db, k, values))
	require.NoError(t, planRetirement(db, k, values, []string{"c1", "c2"}))
	var jobs []SourceCleanup
	require.NoError(t, db.Find(&jobs).Error)
	require.Len(t, jobs, 2)
	saved, err := store.Get(ctx, 7, 9, "v1")
	require.NoError(t, err)
	require.Equal(t, "published", saved.Status)
	usage := NewKBUsage(db)
	ctx = context.WithValue(ctx, types.UsageRecorderContextKey, usage)
	ctx = types.WithExecutionTenant(ctx, 7)
	single := types.WithUsageScope(ctx, "kb")
	types.RecordModelUsage(single, "chat", "m", &types.TokenUsage{PromptTokens: 10, CompletionTokens: 3})
	types.RecordModelUsage(single, "chat", "m", nil)
	types.RecordModelUsage(types.WithUsageScope(ctx, "kb", "other"), "chat", "m", &types.TokenUsage{TotalTokens: 100})
	day := time.Now().UTC().Format(time.DateOnly)
	rows, err := usage.List(ctx, 7, "kb", day, day)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, UsageCounts{Calls: 2, UnreportedCalls: 1, InputTokens: 10, OutputTokens: 3, TotalTokens: 13}, rows[0].UsageCounts)
	run("000056_source_cleanup_dead_letter.down")
	run("000055_source_operations.down")
	run("000054_kb_token_usage.down")
}

func TestSourceOperationsPruneKeepsRecentReceipts(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&SourceOperation{}))
	now := time.Now().UTC()
	rows := []SourceOperation{
		{ID: "old-1", TenantID: 1, KBID: "kb", KnowledgeID: "k1", CallerID: 1, RequestKey: "a", Digest: "d", Status: "published", UpdatedAt: now.Add(-48 * time.Hour)},
		{ID: "old-2", TenantID: 1, KBID: "kb", KnowledgeID: "k2", CallerID: 1, RequestKey: "b", Digest: "d", Status: "failed", UpdatedAt: now.Add(-48 * time.Hour)},
		{ID: "reserved", Status: "accepted", UpdatedAt: now.Add(-72 * time.Hour)},
		{ID: "running", Status: "processing", UpdatedAt: now.Add(-72 * time.Hour)},
		{ID: "recent", TenantID: 1, KBID: "kb", KnowledgeID: "k3", CallerID: 1, RequestKey: "c", Digest: "d", Status: "published", UpdatedAt: now},
	}
	require.NoError(t, db.Create(&rows).Error)
	store := NewSourceOperations(db)
	removed, err := store.Prune(context.Background(), now.Add(-24*time.Hour), 1)
	require.NoError(t, err)
	require.Equal(t, int64(1), removed)
	removed, err = store.Prune(context.Background(), now.Add(-24*time.Hour), 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), removed)
	removed, err = store.Prune(context.Background(), now.Add(-24*time.Hour), 10)
	require.NoError(t, err)
	require.Zero(t, removed)
	var remaining []string
	require.NoError(t, db.Model(&SourceOperation{}).Order("id").Pluck("id", &remaining).Error)
	require.Equal(t, []string{"recent", "reserved", "running"}, remaining)
}
