package business

import (
	"context"
	"testing"
	"time"

	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/stretchr/testify/require"
)

type fakeRetentionRepo struct {
	olderThan time.Time
	limit     int
	result    repository.PurgeResult
}

func (f *fakeRetentionRepo) PurgeEphemeral(_ context.Context, olderThan time.Time, limit int) (repository.PurgeResult, error) {
	f.olderThan, f.limit = olderThan, limit
	return f.result, nil
}

func TestRetentionRunUsesAgeAndBatch(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	repo := &fakeRetentionRepo{result: repository.PurgeResult{Notifications: 2, Statuses: 5}}
	job := NewRetention(repo, WithRetentionClock(func() time.Time { return now }))

	result, err := job.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, repo.result, result)
	require.Equal(t, now.Add(-30*24*time.Hour), repo.olderThan)
	require.Equal(t, 5000, repo.limit)
}

func TestRetentionOptionsOverrideDefaults(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	repo := &fakeRetentionRepo{}
	job := NewRetention(repo, WithRetentionClock(func() time.Time { return now }), WithRetentionAge(time.Hour), WithRetentionBatch(10))

	_, err := job.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, now.Add(-time.Hour), repo.olderThan)
	require.Equal(t, 10, repo.limit)
}
