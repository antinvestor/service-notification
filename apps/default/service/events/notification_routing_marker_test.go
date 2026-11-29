package events

import (
	"context"
	"strings"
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
	"gorm.io/gorm"
)

// countID counts the out.route emits for id.
func countID(rec *recordingEvents, id string) int {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	c := 0
	for _, v := range rec.emitted[NotificationOutRouteEvent] {
		if s, ok := v.(string); ok && s == id {
			c++
		}
	}
	return c
}

func crashAfterClaim(ctx context.Context, t *testing.T, repos saveRepos, n *models.Notification, lease time.Duration) {
	t.Helper()
	func() {
		defer func() { _ = recover() }()
		_ = NewNotificationSave(ctx, &panicOnRoute{}, repos.notifications, repos.statuses, WithRoutingLease(lease)).Execute(ctx, n)
	}()
}

// backdate makes the notification look released and claimed `age` ago.
func backdate(ctx context.Context, t *testing.T, repos saveRepos, id string, age time.Duration) {
	t.Helper()
	at := time.Now().Add(-age)
	require.NoError(t, repos.notifications.Pool().DB(ctx, false).Exec(
		"UPDATE notifications SET released_at = ?, routing_claimed_at = CASE WHEN routing_claimed_at IS NULL THEN NULL ELSE ?::timestamptz END, modified_at = ? WHERE id = ?",
		at, at, at, id).Error)
}

// A routing step only waiting in a backed-up queue is not "stuck": the sweeper waits far
// longer than the save's claim lease, and a duplicate routing step stops at the route
// marker instead of delivering again.
func (s *SaveOrderingSuite) Test_QueuedRoutingIsNotRoutedTwice() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)

		n := released(outboundNotification(ctx))
		n.RecipientContactID = ""
		n.RecipientProfileID = "p-phone"
		rec := &recordingEvents{}
		require.NoError(t, NewNotificationSave(ctx, rec, repos.notifications, repos.statuses).Execute(ctx, n))
		require.Len(t, rec.emitted[NotificationOutRouteEvent], 1)

		// The routing step waits in the backlog for longer than a minute: still left alone.
		backdate(ctx, t, repos, n.GetID(), 5*time.Minute)
		routed, err := NewRoutingSweeper(rec, repos.notifications, DefaultRoutingClaimTimeout).Sweep(ctx)
		require.NoError(t, err)
		require.Zero(t, routed, "a routing step under the claim timeout is not swept")

		// A duplicate routing step (redelivery, or a sweep after a very long backlog) runs
		// twice: only one hands the notification to delivery.
		profiles := &profilesByID{profiles: map[string]*profilev1.ProfileObject{"p-phone": {Id: "p-phone",
			Contacts: []*profilev1.ContactObject{{Id: "c-phone", Type: profilev1.ContactType_MSISDN, Detail: "+254700000001", Verified: true}}}}}
		routeRec := &recordingEvents{}
		route := NewNotificationOutRoute(ctx, routeRec, profiles, repos.notifications, repos.routes)
		id := n.GetID()
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() { require.NoError(t, route.Execute(ctx, &id)) })
		}
		wg.Wait()
		require.Len(t, routeRec.emitted[NotificationOutQueueEvent], 1, "one delivery step")
	})
}

// The inbound routing step has the same guard.
func (s *SaveOrderingSuite) Test_DuplicateInboundRoutingDeliversOnce() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		route := &models.Route{Name: "inbox", Mode: models.RouteModeReceive, RouteType: models.RouteTypeSMSForm, Uri: "mem://inbox"}
		route.GenID(ctx)
		route.TenantID, route.PartitionID = seededTenantID, seededPartitionID
		require.NoError(t, repos.routes.Create(ctx, route))

		n := released(outboundNotification(ctx))
		n.OutBound = false
		n.RouteID = route.GetID()
		require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))

		rec := &recordingEvents{}
		inRoute := NewNotificationInRoute(ctx, nil, rec, repos.notifications, repos.routes)
		id := n.GetID()
		require.NoError(t, inRoute.Execute(ctx, &id))
		require.NoError(t, inRoute.Execute(ctx, &id))
		require.Len(t, rec.emitted[NotificationInQueueEvent], 1)
	})
}

// Rows released and unrouted long before this code shipped are never sent by the sweeper.
func (s *SaveOrderingSuite) Test_SweeperIgnoresAncientRows() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		n := released(outboundNotification(ctx))
		require.NoError(t, repos.notifications.Create(ctx, n)) // as legacy code left it: never claimed
		backdate(ctx, t, repos, n.GetID(), 180*24*time.Hour)

		rec := &recordingEvents{}
		routed, err := NewRoutingSweeper(rec, repos.notifications, DefaultRoutingClaimTimeout).Sweep(ctx)
		require.NoError(t, err)
		require.Zero(t, routed)
		require.Zero(t, countID(rec, n.GetID()))
	})
}

// The sweeper's query is served by its partial index.
func (s *SaveOrderingSuite) Test_SweeperQueryUsesIndex() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		db := repos.notifications.Pool().DB(ctx, false)
		require.NoError(t, db.Exec(`INSERT INTO notifications (id, tenant_id, partition_id, created_at, modified_at, version, state, released_at, routed_at, out_bound)
			SELECT 'n' || g, 'tenant', 'part', now() - (g || ' seconds')::interval, now(), 1, 2,
			       now() - (g || ' seconds')::interval, CASE WHEN g % 1000 = 0 THEN NULL ELSE now() END, true
			FROM generate_series(1, 200000) g`).Error)
		require.NoError(t, db.Exec("ANALYSE notifications").Error)

		query := repository.RoutingStuckQuery(db.Session(&gorm.Session{DryRun: true}), time.Now(),
			DefaultRoutingClaimTimeout, DefaultRoutingSweepMaxAge, 200).Find(&[]*models.Notification{})
		sql := query.Statement.SQL.String()
		var plan []string
		require.NoError(t, db.Raw("EXPLAIN "+sql, query.Statement.Vars...).Scan(&plan).Error)
		joined := strings.Join(plan, "\n")
		t.Log(joined)
		require.Contains(t, joined, "idx_notifications_routing_pending")
	})
}

// A delivery report carrying state CREATED (the proto default) on a delivered notification
// does not reopen routing: a final status ends routing for good.
func (s *SaveOrderingSuite) Test_FinalStatusEndsRouting() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		n := released(outboundNotification(ctx))
		require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))
		h := NewNotificationStatusSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses)
		require.NoError(t, h.Execute(ctx, newStatus(ctx, n, commonv1.STATE_CREATED, commonv1.STATUS_SUCCESSFUL, "ext")))

		backdate(ctx, t, repos, n.GetID(), 20*time.Minute)
		rec := &recordingEvents{}
		routed, err := NewRoutingSweeper(rec, repos.notifications, DefaultRoutingClaimTimeout).Sweep(ctx)
		require.NoError(t, err)
		require.Zero(t, routed)
	})
}

// A notification whose routing keeps lapsing is failed after a bounded number of tries
// instead of being re-routed forever.
func (s *SaveOrderingSuite) Test_SweeperGivesUpAfterMaxAttempts() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		n := released(outboundNotification(ctx))
		crashAfterClaim(ctx, t, repos, n, DefaultRoutingClaimTimeout)

		total := 0
		var statuses []*models.NotificationStatus
		for range maxRoutingAttempts + 1 {
			backdate(ctx, t, repos, n.GetID(), DefaultRoutingClaimTimeout+time.Minute)
			rec := &recordingEvents{}
			_, err := NewRoutingSweeper(rec, repos.notifications, DefaultRoutingClaimTimeout).Sweep(ctx)
			require.NoError(t, err)
			total += countID(rec, n.GetID())
			statuses = append(statuses, rec.statuses()...)
		}
		require.Equal(t, maxRoutingAttempts-1, total, "the save's claim plus the sweeps make maxRoutingAttempts")
		require.Len(t, statuses, 1)
		require.Equal(t, int32(commonv1.STATUS_FAILED), statuses[0].Status)
		require.Equal(t, "routing", statuses[0].Extra["step"])
	})
}

// N replicas sweeping at once, plus a concurrent claim: each lapsed notification is
// routed exactly once.
func (s *SaveOrderingSuite) Test_ConcurrentSweepersRouteOnce() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		var ids []string
		for range 40 {
			n := released(outboundNotification(ctx))
			crashAfterClaim(ctx, t, repos, n, DefaultRoutingClaimTimeout)
			backdate(ctx, t, repos, n.GetID(), DefaultRoutingClaimTimeout+time.Minute)
			ids = append(ids, n.GetID())
		}
		const replicas = 6
		recs := make([]*recordingEvents, replicas)
		var wg sync.WaitGroup
		for i := range replicas {
			recs[i] = &recordingEvents{}
			sw := NewRoutingSweeper(recs[i], repos.notifications, DefaultRoutingClaimTimeout)
			wg.Go(func() { _, err := sw.Sweep(ctx); require.NoError(t, err) })
		}
		other := &recordingEvents{}
		wg.Go(func() {
			for _, id := range ids[:15] {
				if ok, _ := repos.notifications.ClaimRouting(ctx, id, DefaultRoutingClaimTimeout); ok {
					_ = other.Emit(ctx, NotificationOutRouteEvent, id)
				}
			}
		})
		wg.Wait()
		for _, id := range ids {
			c := countID(other, id)
			for _, r := range recs {
				c += countID(r, id)
			}
			require.Equal(t, 1, c, "notification %s", id)
		}
	})
}

// A swept verification code keeps the priority lane.
func (s *SaveOrderingSuite) Test_SweptPrioritySendKeepsLane() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		tmpl, err := repos.templates.GetByName(ctx, "template.profilev1.contact.verification")
		require.NoError(t, err)
		n := released(outboundNotification(ctx))
		n.TemplateID = tmpl.GetID()
		crashAfterClaim(ctx, t, repos, n, DefaultRoutingClaimTimeout)
		backdate(ctx, t, repos, n.GetID(), DefaultRoutingClaimTimeout+time.Minute)

		rec := &laneEvents{}
		sweeper := NewRoutingSweeper(rec, repos.notifications, DefaultRoutingClaimTimeout,
			WithSweepPriorityTemplates(func(context.Context) (map[string]struct{}, error) {
				return map[string]struct{}{tmpl.GetID(): {}}, nil
			}))
		_, err = sweeper.Sweep(ctx)
		require.NoError(t, err)
		require.Equal(t, []bool{true}, rec.priority[NotificationOutRouteEvent])
	})
}

// A redelivered FAILED records the fallback child on its status row: the payload's
// version is 0, so a version-checked update would silently change nothing.
func (s *SaveOrderingSuite) Test_RedeliveredFailureRecordsFallbackID() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)
		n := released(outboundNotification(ctx))
		n.NotificationType = models.RouteTypeWhatsAppForm
		require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))

		failed := newStatus(ctx, n, commonv1.STATE_INACTIVE, commonv1.STATUS_FAILED, "")
		failed.Extra = data.JSONMap{models.StatusExtraFallbackChannel: models.RouteTypeSMSForm}
		saved := *failed
		require.NoError(t, repos.statuses.Create(ctx, &saved)) // first attempt saved the row, then died

		require.NoError(t, NewNotificationStatusSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).
			Execute(ctx, redeliveredStatus(failed)))
		stored, err := repos.statuses.GetByID(ctx, failed.GetID())
		require.NoError(t, err)
		require.NotEmpty(t, stored.Extra.GetString(models.StatusExtraFallbackNotificationID))
	})
}
