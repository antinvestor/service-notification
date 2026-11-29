package events

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
)

// failOn fails the first n emits of event name.
type failOn struct {
	recordingEvents
	failMu sync.Mutex
	name   string
	n      int
}

func (f *failOn) Emit(ctx context.Context, name string, payload any) error {
	f.failMu.Lock()
	if name == f.name && f.n > 0 {
		f.n--
		f.failMu.Unlock()
		return errors.New("queue unavailable")
	}
	f.failMu.Unlock()
	return f.recordingEvents.Emit(ctx, name, payload)
}

func phoneProfiles() *profilesByID {
	return &profilesByID{profiles: map[string]*profilev1.ProfileObject{"p-phone": {Id: "p-phone",
		Contacts: []*profilev1.ContactObject{{Id: "c-phone", Type: profilev1.ContactType_MSISDN, Detail: "+254700000001", Verified: true}}}}}
}

func profileNotification(ctx context.Context) *models.Notification {
	n := released(outboundNotification(ctx))
	n.RecipientContactID = ""
	n.RecipientProfileID = "p-phone"
	return n
}

func inboundRoute(ctx context.Context, t *testing.T, repos saveRepos) *models.Route {
	t.Helper()
	route := &models.Route{Name: "inbox", Mode: models.RouteModeReceive, RouteType: models.RouteTypeSMSForm, Uri: "mem://inbox"}
	route.GenID(ctx)
	route.TenantID, route.PartitionID = seededTenantID, seededPartitionID
	require.NoError(t, repos.routes.Create(ctx, route))
	return route
}

// The routing step marks the notification routed before emitting the delivery step. If
// that emit fails, the mark is undone so the redelivered step (or the sweeper) delivers
// it: exactly once, never zero times.
func (s *SaveOrderingSuite) Test_DeliveryEmitFailureIsRetried() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)

		t.Run("outbound", func(t *testing.T) {
			n := profileNotification(ctx)
			require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))
			f := &failOn{name: NotificationOutQueueEvent, n: 1}
			route := NewNotificationOutRoute(ctx, f, phoneProfiles(), repos.notifications, repos.routes)
			id := n.GetID()
			require.Error(t, route.Execute(ctx, &id), "a failed delivery emit is redelivered")
			require.NoError(t, route.Execute(ctx, &id))
			require.NoError(t, route.Execute(ctx, &id))
			require.Len(t, f.emitted[NotificationOutQueueEvent], 1)
		})

		t.Run("inbound", func(t *testing.T) {
			route := inboundRoute(ctx, t, repos)
			n := released(outboundNotification(ctx))
			n.OutBound = false
			n.RouteID = route.GetID()
			require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))
			f := &failOn{name: NotificationInQueueEvent, n: 1}
			inRoute := NewNotificationInRoute(ctx, nil, f, repos.notifications, repos.routes)
			id := n.GetID()
			require.Error(t, inRoute.Execute(ctx, &id))
			require.NoError(t, inRoute.Execute(ctx, &id))
			require.NoError(t, inRoute.Execute(ctx, &id))
			require.Len(t, f.emitted[NotificationInQueueEvent], 1)
		})
	})
}

// The marker backfill decides from the current status, not from route_id or state:
// notifications whose routing step had not run yet at deploy time are still delivered.
func (s *SaveOrderingSuite) Test_MigrationBackfillFollowsStatus() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		db := repos.notifications.Pool().DB(ctx, false)

		type row struct {
			desc       string
			state      commonv1.STATE
			routeID    string
			status     *commonv1.STATUS
			step       string
			wantRouted bool
		}
		st := func(s commonv1.STATUS) *commonv1.STATUS { return &s }
		rows := []row{
			{desc: "delivery started", state: commonv1.STATE_ACTIVE, routeID: "r", status: st(commonv1.STATUS_IN_PROCESS), wantRouted: true},
			{desc: "failed", state: commonv1.STATE_INACTIVE, status: st(commonv1.STATUS_FAILED), wantRouted: true},
			{desc: "delivered", state: commonv1.STATE_ACTIVE, routeID: "r", status: st(commonv1.STATUS_SUCCESSFUL), wantRouted: true},
			{desc: "routed, delivery queued", state: commonv1.STATE_ACTIVE, routeID: "r", status: st(commonv1.STATUS_QUEUED), step: stepRoutedForQueue, wantRouted: true},
			{desc: "claimed, routing queued", state: commonv1.STATE_CHECKED},
			{desc: "released, routing queued", state: commonv1.STATE_CREATED},
			{desc: "Release status landed, routing queued", state: commonv1.STATE_ACTIVE, status: st(commonv1.STATUS_QUEUED)},
			{desc: "client route id, routing queued", state: commonv1.STATE_CHECKED, routeID: "client-route", status: st(commonv1.STATUS_QUEUED)},
		}
		ids := make([]string, len(rows))
		for i, r := range rows {
			n := released(outboundNotification(ctx))
			n.State = int32(r.state)
			n.RouteID = r.routeID
			if r.status != nil {
				status := newStatus(ctx, n, r.state, *r.status, "")
				if r.step != "" {
					status.Extra["step"] = r.step
				}
				require.NoError(t, repos.statuses.Create(ctx, status))
				n.StatusID = status.GetID()
			}
			require.NoError(t, repos.notifications.Create(ctx, n))
			ids[i] = n.GetID()
		}

		// As before the migration: no markers, migration not applied.
		require.NoError(t, db.Exec(`DROP INDEX IF EXISTS idx_notifications_routing_pending`).Error)
		require.NoError(t, db.Exec(`ALTER TABLE notifications DROP COLUMN routing_claimed_at, DROP COLUMN routed_at, DROP COLUMN routing_attempts`).Error)
		require.NoError(t, db.Exec(`DELETE FROM migrations WHERE name LIKE '%routing_markers%'`).Error)
		require.NoError(t, repos.migrate())

		for i, r := range rows {
			var routed bool
			require.NoError(t, db.Raw(`SELECT routed_at IS NOT NULL FROM notifications WHERE id = ?`, ids[i]).Scan(&routed).Error)
			require.Equal(t, r.wantRouted, routed, r.desc)
		}
	})
}

// The marker columns are added under a lock timeout: a long transaction on the table
// makes the migration fail fast (the setup Job retries) instead of queueing live writers.
func (s *SaveOrderingSuite) Test_MigrationAddsColumnsUnderLockTimeout() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		db := repos.notifications.Pool().DB(ctx, false)
		require.NoError(t, db.Exec(`DROP INDEX IF EXISTS idx_notifications_routing_pending`).Error)
		require.NoError(t, db.Exec(`ALTER TABLE notifications DROP COLUMN routing_claimed_at, DROP COLUMN routed_at, DROP COLUMN routing_attempts`).Error)
		require.NoError(t, db.Exec(`DELETE FROM migrations WHERE name LIKE '%routing_markers%'`).Error)

		holder := db.Begin()
		require.NoError(t, holder.Exec(`SELECT count(*) FROM notifications`).Error)
		defer holder.Rollback()

		done := make(chan error, 1)
		go func() { done <- repos.migrate() }()
		select {
		case err := <-done:
			require.Error(t, err, "the migration gives up while the table is locked")
		case <-time.After(30 * time.Second):
			t.Fatal("the migration waited for the lock without a timeout")
		}
	})
}

// Rows routed by a pod running the previous version (rolling deploy) have no routed
// marker; their status shows delivery started, so the sweeper leaves them alone and a
// duplicate inbound delivery step does not publish again.
func (s *SaveOrderingSuite) Test_RowsRoutedByOldPodsAreNotResent() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		route := inboundRoute(ctx, t, repos)

		in := released(outboundNotification(ctx))
		in.OutBound = false
		in.RouteID = route.GetID()
		out := profileNotification(ctx)
		out.RouteID = seededSMSRouteID
		for _, n := range []*models.Notification{in, out} {
			require.NoError(t, repos.notifications.Create(ctx, n))
			require.NoError(t, NewNotificationStatusSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).
				Execute(ctx, newStatus(ctx, n, commonv1.STATE_ACTIVE, commonv1.STATUS_IN_PROCESS, "")))
			backdate(ctx, t, repos, n.GetID(), 20*time.Minute)
		}

		rec := &recordingEvents{}
		routed, err := NewRoutingSweeper(rec, repos.notifications, DefaultRoutingClaimTimeout).Sweep(ctx)
		require.NoError(t, err)
		require.Zero(t, routed)

		// The inbound delivery step itself skips a notification whose delivery started.
		inQueue := NewNotificationInQueue(ctx, nil, rec, repos.notifications, nil, repos.routes, nil, repos.statuses)
		id := in.GetID()
		require.NoError(t, inQueue.Execute(ctx, &id))
		require.Empty(t, rec.emitted)
	})
}

// Failed claim-then-emit attempts (a queue blip) do not use up the retry budget.
func (s *SaveOrderingSuite) Test_EmitFailuresDoNotUseRoutingAttempts() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		n := released(outboundNotification(ctx))
		f := &failOn{name: NotificationOutRouteEvent, n: repository.MaxRoutingAttempts + 1}
		save := NewNotificationSave(ctx, f, repos.notifications, repos.statuses)
		for range repository.MaxRoutingAttempts + 1 {
			require.Error(t, save.Execute(ctx, redeliveredNotification(n)))
		}
		require.NoError(t, save.Execute(ctx, redeliveredNotification(n)))
		require.Len(t, f.emitted[NotificationOutRouteEvent], 1, "routed once the queue is back")
	})
}

// A failed give-up emit leaves the notification for the next sweep instead of stuck
// without a final status.
func (s *SaveOrderingSuite) Test_GiveUpIsRetryable() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		n := released(outboundNotification(ctx))
		crashAfterClaim(ctx, t, repos, n)
		require.NoError(t, repos.notifications.Pool().DB(ctx, false).Exec(
			"UPDATE notifications SET routing_attempts = ? WHERE id = ?", repository.MaxRoutingAttempts, n.GetID()).Error)
		backdate(ctx, t, repos, n.GetID(), DefaultRoutingClaimTimeout+time.Minute)

		f := &failOn{name: NotificationStatusSaveEvent, n: 1}
		_, err := NewRoutingSweeper(f, repos.notifications, DefaultRoutingClaimTimeout).Sweep(ctx)
		require.Error(t, err)
		_, err = NewRoutingSweeper(f, repos.notifications, DefaultRoutingClaimTimeout).Sweep(ctx)
		require.NoError(t, err)
		statuses := f.statuses()
		require.Len(t, statuses, 1)
		require.Equal(t, "routing", statuses[0].Extra.GetString("step"))
	})
}

func TestValidateRoutingTiming(t *testing.T) {
	require.NoError(t, ValidateRoutingTiming(15*time.Minute, time.Hour))
	require.Error(t, ValidateRoutingTiming(15*time.Minute, 40*time.Minute),
		"the sweep window must outlast every routing attempt")
	require.Error(t, ValidateRoutingTiming(0, time.Hour))
}

var _ = data.JSONMap{}
