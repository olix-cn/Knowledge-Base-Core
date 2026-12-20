package service

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestWithSlugLockReleasesOnlyOwnToken(t *testing.T) {
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	svc := &wikiIngestService{redisClient: client}

	ran := false
	acquired, err := svc.withSlugLock(context.Background(), "kb1", "concept/a", func() error {
		ran = true
		value, getErr := mr.Get("wiki:slug:kb1:concept/a")
		if getErr != nil || value == "" {
			t.Fatalf("lock key missing inside critical section: %q %v", value, getErr)
		}
		// Simulate the lock expiring and another worker taking ownership.
		mr.Set("wiki:slug:kb1:concept/a", "another-owner")
		return nil
	})
	require.NoError(t, err)
	require.True(t, acquired)
	require.True(t, ran)
	value, err := mr.Get("wiki:slug:kb1:concept/a")
	require.NoError(t, err)
	require.Equal(t, "another-owner", value, "unlock must not delete another owner's lock")

	acquired, err = svc.withSlugLock(context.Background(), "kb1", "concept/b", func() error { return nil })
	require.NoError(t, err)
	require.True(t, acquired)
	require.False(t, mr.Exists("wiki:slug:kb1:concept/b"), "own lock is released after the critical section")
}

func TestWithSlugLockFailsClosedWhenRedisUnavailable(t *testing.T) {
	mr := miniredis.RunT(t)
	addr := mr.Addr()
	mr.Close()
	client := redis.NewClient(&redis.Options{
		Addr:        addr,
		DialTimeout: 200 * time.Millisecond,
		MaxRetries:  -1,
	})
	t.Cleanup(func() { _ = client.Close() })
	svc := &wikiIngestService{redisClient: client}

	ran := false
	acquired, err := svc.withSlugLock(context.Background(), "kb1", "concept/a", func() error {
		ran = true
		return nil
	})
	require.Error(t, err)
	require.False(t, acquired)
	require.False(t, ran, "redis failure must not run the critical section unlocked")
}
