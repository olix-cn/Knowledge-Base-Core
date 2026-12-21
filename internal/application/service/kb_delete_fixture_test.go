package service

import (
	"context"

	"github.com/hibiken/asynq"
	"knowledge-base-core/internal/types"
)

type kbDeleteKBRepo struct {
	fakeKBRepo
	deletedID string
}

func (r *kbDeleteKBRepo) DeleteKnowledgeBase(_ context.Context, payload types.KBDeletePayload) error {
	r.deletedID = payload.KnowledgeBaseID
	delete(r.rows, r.deletedID)
	return nil
}

type kbDeleteTaskEnqueuer struct{}

func (kbDeleteTaskEnqueuer) Enqueue(_ *asynq.Task, _ ...asynq.Option) (*asynq.TaskInfo, error) {
	return &asynq.TaskInfo{ID: "kb-delete-task"}, nil
}
