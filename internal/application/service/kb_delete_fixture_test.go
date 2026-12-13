package service

import (
	"context"
	"github.com/hibiken/asynq"
)

type kbDeleteKBRepo struct {
	fakeKBRepo
	deletedID string
}

func (r *kbDeleteKBRepo) DeleteKnowledgeBase(_ context.Context, id string) error {
	r.deletedID = id
	delete(r.rows, id)
	return nil
}

type kbDeleteTaskEnqueuer struct{}

func (kbDeleteTaskEnqueuer) Enqueue(_ *asynq.Task, _ ...asynq.Option) (*asynq.TaskInfo, error) {
	return &asynq.TaskInfo{ID: "kb-delete-task"}, nil
}
