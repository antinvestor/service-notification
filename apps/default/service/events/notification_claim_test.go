package events

import (
	"context"
	"testing"
	"time"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
)

// panicOnRoute simulates the pod dying between the routing claim and the routing emit.
type panicOnRoute struct{ recordingEvents }

func (p *panicOnRoute) Emit(ctx context.Context, name string, payload any) error {
	if name == NotificationOutRouteEvent || name == NotificationInRouteEvent {
		panic("pod killed between claim and emit")
	}
	return p.recordingEvents.Emit(ctx, name, payload)
}

// A claim whose routing emit never happened (the pod died) must not leave the
// notification stuck: within the lease a redelivery does not route it a second time,
// after the lease a redelivery or the sweeper routes it exactly once.
func (s *SaveOrderingSuite) Test_CrashAfterClaimIsRecovered() {
	const lease = time.Second

	crash := func(t *testing.T, ctx context.Context, repos saveRepos) *recordingEvents {
		t.Helper()
		n := released(outboundNotification(ctx))
		func() {
			defer func() { _ = recover() }()
			_ = NewNotificationSave(ctx, &panicOnRoute{}, repos.notifications, repos.statuses, WithRoutingLease(lease)).
				Execute(ctx, n)
		}()

		rec := &recordingEvents{}
		save := NewNotificationSave(ctx, rec, repos.notifications, repos.statuses, WithRoutingLease(lease))
		require.NoError(t, save.Execute(ctx, redeliveredNotification(n)))
		require.Empty(t, rec.emitted[NotificationOutRouteEvent], "the claim is held within its lease")
		rec.emitted = map[string][]any{"notification": {n}}
		return rec
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)

		t.Run("redelivery after the lease", func(t *testing.T) {
			rec := crash(t, ctx, repos)
			n := rec.emitted["notification"][0].(*models.Notification)
			time.Sleep(lease + 200*time.Millisecond)
			routing := &recordingEvents{}
			save := NewNotificationSave(ctx, routing, repos.notifications, repos.statuses, WithRoutingLease(lease))
			require.NoError(t, save.Execute(ctx, redeliveredNotification(n)))
			require.NoError(t, save.Execute(ctx, redeliveredNotification(n)))
			require.Len(t, routing.emitted[NotificationOutRouteEvent], 1)
		})

		t.Run("sweeper after the lease", func(t *testing.T) {
			rec := crash(t, ctx, repos)
			n := rec.emitted["notification"][0].(*models.Notification)
			time.Sleep(lease + 200*time.Millisecond)
			routing := &recordingEvents{}
			sweeper := NewRoutingSweeper(routing, repos.notifications, lease)
			_, err := sweeper.Sweep(ctx)
			require.NoError(t, err)
			_, err = sweeper.Sweep(ctx)
			require.NoError(t, err)
			var routed int
			for _, id := range routing.emitted[NotificationOutRouteEvent] {
				if id == n.GetID() {
					routed++
				}
			}
			require.Equal(t, 1, routed, "the sweeper routes a stuck notification once")
		})
	})
}
