package events

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The per-notification queue-open failure counts must not grow without bound: entries
// expire, and the tracker holds at most its capacity.
func TestPublisherFailureTrackerIsBounded(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tr := newPublisherFailureTracker(3, time.Minute)
	tr.now = func() time.Time { return now }

	require.Equal(t, 1, tr.record("a"))
	require.Equal(t, 2, tr.record("a"))

	now = now.Add(2 * time.Minute)
	require.Equal(t, 1, tr.record("a"), "an expired count starts again")

	for i := range 10 {
		tr.record(fmt.Sprintf("n-%d", i))
	}
	require.LessOrEqual(t, tr.size(), 3)

	tr.forget("n-9")
	require.Equal(t, 1, tr.record("n-9"))
}
