package events

import (
	"context"
	"sync"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
)

// The queue redelivers a save whose ack was lost after it saved and routed. Routing it
// again would send the code twice.
func (s *SaveOrderingSuite) Test_AckLostRedeliveryRoutesOnce() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		n := released(outboundNotification(ctx))
		rec := &recordingEvents{}
		h := NewNotificationSave(ctx, rec, repos.notifications, repos.statuses)

		require.NoError(t, h.Execute(ctx, n))
		require.NoError(t, h.Execute(ctx, redeliveredNotification(n)))
		require.Len(t, rec.emitted[NotificationOutRouteEvent], 1, "a redelivered save must not route again")
	})
}

// Concurrent deliveries of one save (redelivery racing the original) route it once.
func (s *SaveOrderingSuite) Test_ConcurrentSaveDeliveriesRouteOnce() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		n := released(outboundNotification(ctx))
		rec := &recordingEvents{}
		h := NewNotificationSave(ctx, rec, repos.notifications, repos.statuses)

		var wg sync.WaitGroup
		errs := make(chan error, 6)
		for range 6 {
			payload := redeliveredNotification(n)
			wg.Go(func() { errs <- h.Execute(ctx, payload) })
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}
		require.Len(t, rec.emitted[NotificationOutRouteEvent], 1)
	})
}

// A redelivered FAILED status asks for the fallback again; the fallback child must still
// be routed only once.
func (s *SaveOrderingSuite) Test_RedeliveredFailureRoutesFallbackOnce() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		parent := released(outboundNotification(ctx))
		parent.NotificationType = models.RouteTypeWhatsAppForm
		require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, parent))

		failed := newStatus(ctx, parent, commonv1.STATE_INACTIVE, commonv1.STATUS_FAILED, "")
		failed.Extra = data.JSONMap{models.StatusExtraFallbackChannel: models.RouteTypeSMSForm}

		statusEvents := &recordingEvents{}
		statusHandler := NewNotificationStatusSave(ctx, statusEvents, repos.notifications, repos.statuses)
		require.NoError(t, statusHandler.Execute(ctx, failed))
		require.NoError(t, statusHandler.Execute(ctx, redeliveredStatus(failed)))

		routing := &recordingEvents{}
		saveHandler := NewNotificationSave(ctx, routing, repos.notifications, repos.statuses)
		children := statusEvents.emitted[NotificationSaveEvent]
		require.NotEmpty(t, children)
		for _, child := range children {
			require.NoError(t, saveHandler.Execute(ctx, redeliveredNotification(child.(*models.Notification))))
		}
		require.Len(t, routing.emitted[NotificationOutRouteEvent], 1, "the fallback is routed once")
	})
}

// Delivery that already started (IN_PROCESS or later) is not published again when the
// delivery step is redelivered.
func (s *SaveOrderingSuite) Test_OutQueueSkipsStartedDelivery() {
	tests := []struct {
		name   string
		state  commonv1.STATE
		status commonv1.STATUS
	}{
		{name: "in process", state: commonv1.STATE_ACTIVE, status: commonv1.STATUS_IN_PROCESS},
		{name: "successful", state: commonv1.STATE_ACTIVE, status: commonv1.STATUS_SUCCESSFUL},
		{name: "failed", state: commonv1.STATE_INACTIVE, status: commonv1.STATUS_FAILED},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				n := released(outboundNotification(ctx))
				n.RouteID = "route-never-loaded"
				require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))
				st := newStatus(ctx, n, tt.state, tt.status, "")
				require.NoError(t, NewNotificationStatusSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, st))

				rec := &recordingEvents{}
				handler := NewNotificationOutQueue(ctx, nil, rec, nil, nil, repos.notifications, repos.statuses,
					nil, nil, nil, nil)
				id := n.GetID()
				require.NoError(t, handler.Execute(ctx, &id))
				require.Empty(t, rec.emitted, "a started delivery is neither published nor failed again")
			})
		}
	})
}

// A failure reported after the notification was delivered does not apply, so it must
// not send the message again on the fallback channel.
func (s *SaveOrderingSuite) Test_LateFailureAfterSuccessSpawnsNoFallback() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		n := released(outboundNotification(ctx))
		n.NotificationType = models.RouteTypeWhatsAppForm
		require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))

		rec := &recordingEvents{}
		handler := NewNotificationStatusSave(ctx, rec, repos.notifications, repos.statuses)
		require.NoError(t, handler.Execute(ctx, newStatus(ctx, n, commonv1.STATE_INACTIVE, commonv1.STATUS_SUCCESSFUL, "")))

		failed := newStatus(ctx, n, commonv1.STATE_INACTIVE, commonv1.STATUS_FAILED, "")
		failed.Extra = data.JSONMap{models.StatusExtraFallbackChannel: models.RouteTypeSMSForm}
		require.NoError(t, handler.Execute(ctx, failed))

		require.Empty(t, rec.emitted[NotificationSaveEvent], "no fallback for a delivered notification")
	})
}

// laneEvents records whether each emit ran on the priority lane.
type laneEvents struct {
	recordingEvents
	priority map[string][]bool
}

func (l *laneEvents) Emit(ctx context.Context, name string, payload any) error {
	l.mu.Lock()
	if l.priority == nil {
		l.priority = map[string][]bool{}
	}
	l.priority[name] = append(l.priority[name], IsPriorityLane(ctx))
	l.mu.Unlock()
	return l.recordingEvents.Emit(ctx, name, payload)
}

// The fallback send scheduled by a failure on the priority lane stays on the lane.
func (s *SaveOrderingSuite) Test_FallbackOfPrioritySendKeepsLane() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		n := released(outboundNotification(ctx))
		n.NotificationType = models.RouteTypeWhatsAppForm
		require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))

		failed := newStatus(ctx, n, commonv1.STATE_INACTIVE, commonv1.STATUS_FAILED, "")
		failed.Extra = data.JSONMap{models.StatusExtraFallbackChannel: models.RouteTypeSMSForm}
		rec := &laneEvents{}
		require.NoError(t, NewNotificationStatusSave(ctx, rec, repos.notifications, repos.statuses).
			Execute(WithPriorityLane(ctx), failed))
		require.Equal(t, []bool{true}, rec.priority[NotificationSaveEvent])
	})
}
