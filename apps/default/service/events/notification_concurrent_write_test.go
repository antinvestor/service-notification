package events

import (
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
)

// A status save must not make other writers of the notification lose their update: the
// route step loads the row, waits on the profile service, then writes route_id while a
// status lands.
func (s *SaveOrderingSuite) Test_StatusSaveDoesNotLoseConcurrentRouteWrite() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		n := released(outboundNotification(ctx))
		require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))
		loaded, err := repos.notifications.GetByID(ctx, n.GetID())
		require.NoError(t, err)

		require.NoError(t, NewNotificationStatusSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).
			Execute(ctx, newStatus(ctx, n, commonv1.STATE_ACTIVE, commonv1.STATUS_QUEUED, "")))

		loaded.RouteID = "route-x"
		rows, err := repos.notifications.Update(ctx, loaded, "route_id", "notification_type")
		require.NoError(t, err)
		require.Equal(t, int64(1), rows, "the route write must apply")
		stored, err := repos.notifications.GetByID(ctx, n.GetID())
		require.NoError(t, err)
		require.Equal(t, "route-x", stored.RouteID)
	})
}
