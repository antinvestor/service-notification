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
	// batches are the results of successive calls; the last repeats.
	batches []repository.PurgeResult
	calls   int
}

func (f *fakeRetentionRepo) PurgeEphemeral(_ context.Context, olderThan time.Time, limit int) (repository.PurgeResult, error) {
	f.olderThan, f.limit = olderThan, limit
	i := min(f.calls, len(f.batches)-1)
	f.calls++
	res := f.batches[i]
	if res.Selected == 0 {
		res.Selected = res.Notifications
	}
	return res, nil
}

func fixedClock(now time.Time) func() time.Time { return func() time.Time { return now } }

func TestRetentionRunUsesAgeAndBatch(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	repo := &fakeRetentionRepo{batches: []repository.PurgeResult{{Notifications: 2, Statuses: 5}}}
	job := NewRetention(repo, WithRetentionClock(fixedClock(now)))

	result, err := job.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, result.Notifications)
	require.Equal(t, 5, result.Statuses)
	require.Equal(t, now.Add(-30*24*time.Hour), repo.olderThan)
	require.Equal(t, 5000, repo.limit)
	require.Equal(t, 1, result.Batches)
	require.False(t, result.More)
}

func TestRetentionOptionsOverrideDefaults(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	repo := &fakeRetentionRepo{batches: []repository.PurgeResult{{}}}
	job := NewRetention(repo, WithRetentionClock(fixedClock(now)), WithRetentionAge(time.Hour), WithRetentionBatch(10))

	_, err := job.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, now.Add(-time.Hour), repo.olderThan)
	require.Equal(t, 10, repo.limit)
}

// A run keeps taking batches until one comes back short: the backlog is drained in one
// run, not 5,000 rows an hour.
func TestRetentionRunLoopsUntilABatchIsShort(t *testing.T) {
	t.Parallel()
	repo := &fakeRetentionRepo{batches: []repository.PurgeResult{
		{Notifications: 10, Statuses: 12}, {Notifications: 10, Statuses: 11}, {Notifications: 3, Statuses: 3},
	}}
	job := NewRetention(repo, WithRetentionBatch(10))

	result, err := job.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, 3, repo.calls)
	require.Equal(t, 3, result.Batches)
	require.Equal(t, 23, result.Notifications)
	require.Equal(t, 26, result.Statuses)
	require.False(t, result.More, "the last batch was short: nothing remains")
}

// A run stops at its time budget and says work remains, so one step never outlives the
// HTTP deadlines around it.
func TestRetentionRunStopsAtItsBudget(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	repo := &fakeRetentionRepo{batches: []repository.PurgeResult{{Notifications: 10, Statuses: 10}}}
	clock := func() time.Time { // every reading is a second later
		now = now.Add(time.Second)
		return now
	}
	job := NewRetention(repo, WithRetentionBatch(10), WithRetentionBudget(3*time.Second), WithRetentionClock(clock))

	result, err := job.Run(context.Background())
	require.NoError(t, err)
	require.Less(t, repo.calls, 10, "bounded by the budget")
	require.Positive(t, repo.calls)
	require.True(t, result.More, "the last batch was full: work remains")
}

// A batch that selected a full set but deleted none (an overlapping run took them) is not
// "nothing left": the run goes on and, at its budget, reports more.
func TestRetentionRunDoesNotTrustAnEmptyDeleteOfAFullSelection(t *testing.T) {
	t.Parallel()
	repo := &fakeRetentionRepo{batches: []repository.PurgeResult{{Selected: 10, Notifications: 0}}}
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { now = now.Add(time.Second); return now }
	job := NewRetention(repo, WithRetentionBatch(10), WithRetentionBudget(3*time.Second), WithRetentionClock(clock))

	result, err := job.Run(context.Background())
	require.NoError(t, err)
	require.Greater(t, repo.calls, 1)
	require.True(t, result.More)
}
