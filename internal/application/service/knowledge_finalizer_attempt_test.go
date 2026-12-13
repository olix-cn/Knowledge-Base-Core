package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hibiken/asynq"
	"github.com/stretchr/testify/require"
	apprepo "knowledge-base-core/internal/application/repository"
	"knowledge-base-core/internal/types"
)

type supersedingSummaryQueue struct{ duringCall func() }

func (q supersedingSummaryQueue) Enqueue(task *asynq.Task, _ ...asynq.Option) (*asynq.TaskInfo, error) {
	if task.Type() == types.TypeSummaryGeneration {
		q.duringCall()
	}
	if task.Type() == types.TypeQuestionGeneration {
		return nil, errors.New("queue unavailable")
	}
	return &asynq.TaskInfo{ID: "queued", Type: task.Type()}, nil
}

func TestPostProcessShortfallUsesResolvedParseAttempt(t *testing.T) {
	ctx := context.Background()
	service, db := newKnowledgeSharedAccessService(t, nil)
	require.NoError(t, db.Exec(spanTrackerTestDDL).Error)
	seedKnowledge(t, db, &types.Knowledge{
		ID: "doc", TenantID: 7, KnowledgeBaseID: "kb", Type: "file", ParseStatus: types.ParseStatusProcessing,
	})
	tracker := NewSpanTracker(apprepo.NewKnowledgeSpanRepository(db), db)
	_, _, err := tracker.OpenAttempt(ctx, "doc", "")
	require.NoError(t, err)
	queued := false
	queue := supersedingSummaryQueue{duringCall: func() {
		queued = true
		_, attempt, err := tracker.OpenAttempt(ctx, "doc", "")
		require.NoError(t, err)
		require.Equal(t, 2, attempt)
		require.NoError(t, db.Model(&types.Knowledge{}).Where("id = ?", "doc").Updates(map[string]interface{}{
			"parse_status": types.ParseStatusProcessing, "pending_subtasks_count": 0,
		}).Error)
		seeded, err := service.repo.SetFinalizing(ctx, "doc", 2)
		require.NoError(t, err)
		require.True(t, seeded)
	}}
	post := &KnowledgePostProcessService{
		knowledgeRepo: service.repo, spanTracker: tracker, taskEnqueuer: queue,
		kbService: &wikiEnqueueFailureKBService{kb: &types.KnowledgeBase{
			ID: "kb", TenantID: 7, QuestionGenerationConfig: &types.QuestionGenerationConfig{Enabled: true, QuestionCount: 1},
		}},
		chunkRepo: &wikiEnqueueFailureChunkRepo{chunks: []*types.Chunk{
			{
				ID: "c1", TenantID: 7, KnowledgeID: "doc", KnowledgeBaseID: "kb",
				ChunkType: types.ChunkTypeText, Content: "Alice pays Bob.",
			},
			{
				ID: "c2", TenantID: 7, KnowledgeID: "doc", KnowledgeBaseID: "kb",
				ChunkType: types.ChunkTypeText, Content: "Payment is due.",
			},
		}},
	}
	// Legacy payload: Handle resolves its owner to attempt one before fan-out.
	payload, err := json.Marshal(types.KnowledgePostProcessPayload{
		TenantID: 7, KnowledgeID: "doc", KnowledgeBaseID: "kb",
	})
	require.NoError(t, err)
	require.NoError(t, post.Handle(ctx, asynq.NewTask(types.TypeKnowledgePostProcess, payload)))
	require.True(t, queued)
	current, err := service.repo.GetKnowledgeByID(ctx, 7, "doc")
	require.NoError(t, err)
	require.Equal(t, 2, current.PendingSubtasksCount, "un-enqueued slots still belong to the resolved old attempt")
	require.Equal(t, types.ParseStatusFinalizing, current.ParseStatus)
}
