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
	run("000055_source_operations.down")
	run("000054_kb_token_usage.down")
}
