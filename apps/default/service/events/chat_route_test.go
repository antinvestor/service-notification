package events

import (
	"context"
	"sync"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/pkg/constants"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// captureWorker records what is published to a route's queue.
type captureWorker struct {
	mu       sync.Mutex
	headers  []map[string]string
	payloads [][]byte
}

func (w *captureWorker) Handle(_ context.Context, headers map[string]string, payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.headers = append(w.headers, headers)
	w.payloads = append(w.payloads, payload)
	return nil
}

func (w *captureWorker) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.payloads)
}

func (s *RoutePublishSuite) newChatRoute(ctx context.Context, t *testing.T, env routeEnv, name, mode string) (*models.Route, *captureWorker) {
	t.Helper()
	topic := "mem://chat-" + name + "-" + util.RandomAlphaNumericString(8)
	route := &models.Route{Name: name, Mode: mode, RouteType: "chat", Uri: topic}
	route.GenID(ctx)
	route.TenantID = seededTenantID
	route.PartitionID = seededPartitionID
	require.NoError(t, env.routes.Create(ctx, route))

	sink := &captureWorker{}
	require.NoError(t, env.qMan.AddPublisher(ctx, "owner-"+route.ID, topic))
	require.NoError(t, env.qMan.AddSubscriber(ctx, "sink-"+route.ID, topic, sink))
	return route, sink
}

// An inbound message whose source is only a profile (the chat integration knows no
// contact) on an rx route of type chat is routed and published to that route's queue with
// the tenancy and route headers.
func (s *RoutePublishSuite) Test_ReceiveWithProfileOnlySource() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, env := s.createEnv(t, dep)
		route, sink := s.newChatRoute(ctx, t, env, "overdo-in", models.RouteModeReceive)

		n := &models.Notification{
			SenderProfileID: "p-no-contacts", NotificationType: "chat", RouteID: route.ID,
			Message: "done with the report", OutBound: false,
		}
		n.GenID(ctx)
		n.TenantID = seededTenantID
		n.PartitionID = seededPartitionID
		require.NoError(t, env.notifications.Create(ctx, n))
		id := n.GetID()

		rec := &recordingEvents{}
		require.NoError(t, NewNotificationInRoute(ctx, env.qMan, rec, env.notifications, env.routes).Execute(ctx, &id))
		require.Len(t, rec.emitted[NotificationInQueueEvent], 1, "routed on to delivery")

		routed, err := env.notifications.GetByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, route.ID, routed.RouteID)
		require.Equal(t, "chat", routed.NotificationType)

		require.NoError(t, NewNotificationInQueue(ctx, env.qMan, rec, env.notifications, env.languages, env.routes, nil, nil).Execute(ctx, &id))
		require.Eventually(t, func() bool { return sink.count() == 1 }, 5*time.Second, 50*time.Millisecond)

		sink.mu.Lock()
		defer sink.mu.Unlock()
		require.Equal(t, route.ID, sink.headers[0][constants.RouteIDHeaderName])
		require.Equal(t, seededTenantID, sink.headers[0][constants.TenantIDHeaderName])
		require.Equal(t, seededPartitionID, sink.headers[0][constants.PartitionIDHeaderName])
		var got notificationv1.Notification
		require.NoError(t, proto.Unmarshal(sink.payloads[0], &got))
		require.Equal(t, "p-no-contacts", got.GetSource().GetProfileId())
		require.Equal(t, "done with the report", got.GetData())
	})
}

// An outbound notification addressed to a profile and pinned to a tx route of type chat
// is routed to that route even when the profile has no contacts at all.
func (s *RoutePublishSuite) Test_SendWithChatRoute() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, env := s.createEnv(t, dep)
		route, _ := s.newChatRoute(ctx, t, env, "overdo-chat", models.RouteModeTransmit)

		n := &models.Notification{RecipientProfileID: "p-no-contacts", RouteID: route.ID, Message: "plan your day", OutBound: true}
		n.GenID(ctx)
		n.TenantID = seededTenantID
		n.PartitionID = seededPartitionID
		require.NoError(t, env.notifications.Create(ctx, n))
		id := n.GetID()

		profiles := &profilesByID{profiles: map[string]*profilev1.ProfileObject{"p-no-contacts": {Id: "p-no-contacts"}}}
		rec := &recordingEvents{}
		require.NoError(t, NewNotificationOutRoute(ctx, rec, profiles, env.notifications, env.routes, nil).Execute(ctx, &id))

		statuses := rec.statuses()
		require.Len(t, statuses, 1)
		require.Equal(t, int32(commonv1.STATUS_QUEUED), statuses[0].Status, "%v", statuses[0].Extra)
		require.Len(t, rec.emitted[NotificationOutQueueEvent], 1)

		saved, err := env.notifications.GetByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, route.ID, saved.RouteID)
		require.Equal(t, "chat", saved.NotificationType)
		require.Empty(t, saved.RecipientContactID, "no contact is invented for the profile")
	})
}
