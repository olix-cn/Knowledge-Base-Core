package service

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"knowledge-base-core/internal/types/interfaces"
)

// flakyFinalizeRepo fails the first `failures` FinalizeSubtask calls.
type flakyFinalizeRepo struct {
	interfaces.KnowledgeRepository
	mu        sync.Mutex
	failures  int
	calls     int
	successes int
}

func (r *flakyFinalizeRepo) FinalizeSubtask(context.Context, string, int) (int, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.calls <= r.failures {
		return 0, false, errors.New("serialization failure")
	}
	r.successes++
	return 0, false, nil
}

// The release is the only thing that drains a finished task's slot, so one
// transient DB error must not strand the row in "finalizing".
func TestFinalizeSubtaskDetachedRetriesTransientFailure(t *testing.T) {
	repo := &flakyFinalizeRepo{failures: subtaskSlotReleaseAttempts - 1}

	finalizeSubtaskDetached(context.Background(), repo, "k-1", "summary", nil, false, true, 0)

	assert.Equal(t, subtaskSlotReleaseAttempts, repo.calls)
	assert.Equal(t, 1, repo.successes)
}

func TestReleaseSubtaskSlotGivesUpAfterBoundedRetries(t *testing.T) {
	repo := &flakyFinalizeRepo{failures: subtaskSlotReleaseAttempts + 5}

	err := releaseSubtaskSlot(context.Background(), repo, "k-1", 0)

	require.Error(t, err)
	assert.Equal(t, subtaskSlotReleaseAttempts, repo.calls)
}

// The release rides a detached context: a worker whose own context is
// already cancelled (shutdown) must still drain its slot.
func TestReleaseSubtaskSlotIgnoresCallerCancellation(t *testing.T) {
	repo := &flakyFinalizeRepo{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	require.NoError(t, releaseSubtaskSlot(ctx, repo, "k-1", 0))
	assert.Equal(t, 1, repo.successes)
}
