package events

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	aconfig "github.com/antinvestor/service-notification/apps/default/config"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	internaltests "github.com/antinvestor/service-notification/pkg/tests"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/queue"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// RoutePublishSuite covers delivery to a route whose publisher this process has not
// registered yet, as after every restart.
type RoutePublishSuite struct {
	internaltests.BaseTestSuite
}

func TestRoutePublishSuite(t *testing.T) {
	suite.Run(t, new(RoutePublishSuite))
}

type routeEnv struct {
	qMan          queue.Manager
	notifications repository.NotificationRepository
	languages     repository.LanguageRepository
	routes        repository.RouteRepository
}

func (s *RoutePublishSuite) createEnv(t *testing.T, depOpts *definition.DependencyOption) (context.Context, routeEnv) {
	ctx := t.Context()
	cfg, err := config.FromEnv[aconfig.NotificationConfig]()
	require.NoError(t, err)
	cfg.DatabaseMigrate = true
	cfg.RunServiceSecurely = false
	cfg.ServerPort = ""

	res := depOpts.ByIsDatabase(ctx)
	testDS, cleanup, err := res.GetRandomisedDS(ctx, depOpts.Prefix())
	require.NoError(t, err)
	t.Cleanup(func() { cleanup(ctx) })
	cfg.DatabasePrimaryURL = []string{testDS.String()}
	cfg.DatabaseReplicaURL = []string{testDS.String()}

	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithConfig(&cfg), frame.WithDatastore(), frametests.WithNoopDriver())
	t.Cleanup(func() { internaltests.StopWhenIdle(svc) })
	svc.Init(ctx)
	dbPool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), "../../migrations/0001"))
	require.NoError(t, svc.Run(ctx, ""))

	return ctx, routeEnv{
		qMan:          svc.QueueManager(),
		notifications: repository.NewNotificationRepository(ctx, dbPool, svc.WorkManager()),
		languages:     repository.NewLanguageRepository(ctx, dbPool, svc.WorkManager()),
		routes:        repository.NewRouteRepository(ctx, dbPool, svc.WorkManager()),
	}
}

// failingRoutes simulates the database being unavailable while a route is loaded.
type failingRoutes struct {
	repository.RouteRepository
}

func (failingRoutes) GetByID(context.Context, string) (*models.Route, error) {
	return nil, errors.New("connection refused")
}

type sinkWorker struct {
	mu       sync.Mutex
	received int
}

func (w *sinkWorker) Handle(context.Context, map[string]string, []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.received++
	return nil
}

func (w *sinkWorker) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.received
}

// The inbound queue step delivers to a route it has not used yet, fails a notification
// whose route does not exist exactly once without asking for redelivery, and asks for
// redelivery without failing the notification when the route cannot be loaded right now.
func (s *RoutePublishSuite) Test_InQueuePublishToRoute() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, env := s.createEnv(t, dep)

		topic := "mem://route-sink-" + util.RandomAlphaNumericString(8)
		route := &models.Route{Name: "load sink", Mode: models.RouteModeReceive, RouteType: models.RouteTypeSMSForm, Uri: topic}
		route.GenID(ctx)
		route.TenantID = seededTenantID
		route.PartitionID = seededPartitionID
		require.NoError(t, env.routes.Create(ctx, route))

		// A subscriber on the route's topic stands in for the consuming service.
		sink := &sinkWorker{}
		require.NoError(t, env.qMan.AddPublisher(ctx, "sink-owner-"+route.ID, topic))
		require.NoError(t, env.qMan.AddSubscriber(ctx, "sink-"+route.ID, topic, sink))

		tests := []struct {
			name        string
			routeID     string
			routes      repository.RouteRepository
			wantErr     bool
			wantFailed  bool
			wantStep    string
			wantDeliver bool
		}{
			{name: "unregistered route is loaded and delivered to", routeID: route.ID, routes: env.routes, wantDeliver: true},
			{name: "missing route fails the notification once", routeID: "route-load-sink", routes: env.routes,
				wantFailed: true, wantStep: "load_route"},
			{name: "route lookup error is retried without failing", routeID: "route-db-down", routes: failingRoutes{env.routes},
				wantErr: true},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				n := &models.Notification{RouteID: tt.routeID, RecipientContactID: "c-1", Message: "hi"}
				n.GenID(ctx)
				n.TenantID = seededTenantID
				n.PartitionID = seededPartitionID
				require.NoError(t, env.notifications.Create(ctx, n))

				rec := &recordingEvents{}
				handler := NewNotificationInQueue(ctx, env.qMan, rec, env.notifications, env.languages, tt.routes, nil, nil)
				before := sink.count()
				id := n.GetID()
				err := handler.Execute(ctx, &id)

				if tt.wantErr {
					require.Error(t, err, "a transient failure must be redelivered")
				} else {
					require.NoError(t, err, "a handled outcome must not be redelivered")
				}

				var failed []*models.NotificationStatus
				for _, st := range rec.statuses() {
					if commonv1.STATUS(st.Status) == commonv1.STATUS_FAILED {
						failed = append(failed, st)
					}
				}
				if tt.wantFailed {
					require.Len(t, failed, 1)
					require.Equal(t, tt.wantStep, failed[0].Extra["step"])
					require.Contains(t, failed[0].Extra["error"], tt.routeID)
				} else {
					require.Empty(t, failed)
				}

				if tt.wantDeliver {
					require.Eventually(t, func() bool { return sink.count() > before }, 5*time.Second, 50*time.Millisecond)
				}
			})
		}
	})
}

// A route whose queue URI can never be opened is retried a bounded number of times, then
// fails the notification instead of being redelivered forever.
func (s *RoutePublishSuite) Test_UninitialisableRouteFailsAfterBoundedAttempts() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, env := s.createEnv(t, dep)

		route := &models.Route{Name: "broken", Mode: models.RouteModeReceive, RouteType: models.RouteTypeSMSForm,
			Uri: "nodriver://never-" + util.RandomAlphaNumericString(6)}
		route.GenID(ctx)
		route.TenantID = seededTenantID
		route.PartitionID = seededPartitionID
		require.NoError(t, env.routes.Create(ctx, route))

		n := &models.Notification{RouteID: route.ID, RecipientContactID: "c-1", Message: "hi"}
		n.GenID(ctx)
		n.TenantID = seededTenantID
		n.PartitionID = seededPartitionID
		require.NoError(t, env.notifications.Create(ctx, n))

		rec := &recordingEvents{}
		handler := NewNotificationInQueue(ctx, env.qMan, rec, env.notifications, env.languages, env.routes, nil, nil)
		id := n.GetID()

		for attempt := 1; attempt < maxRoutePublisherAttempts; attempt++ {
			require.Error(t, handler.Execute(ctx, &id), "attempt %d is redelivered", attempt)
			require.Empty(t, rec.statuses(), "attempt %d does not fail the notification", attempt)
		}
		require.NoError(t, handler.Execute(ctx, &id), "the last attempt settles the notification")
		statuses := rec.statuses()
		require.Len(t, statuses, 1)
		require.Equal(t, int32(commonv1.STATUS_FAILED), statuses[0].Status)
		require.Equal(t, "load_route", statuses[0].Extra["step"])
		require.Contains(t, statuses[0].Extra["error"], route.ID)
	})
}

// After a successful publish, a failed in-process status emit is logged, not redelivered:
// redelivering would publish the message again.
func (s *RoutePublishSuite) Test_InQueueDoesNotRepublishAfterStatusEmitFailure() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, env := s.createEnv(t, dep)
		topic := "mem://route-sink-" + util.RandomAlphaNumericString(8)
		route := &models.Route{Name: "sink", Mode: models.RouteModeReceive, RouteType: models.RouteTypeSMSForm, Uri: topic}
		route.GenID(ctx)
		route.TenantID, route.PartitionID = seededTenantID, seededPartitionID
		require.NoError(t, env.routes.Create(ctx, route))
		sink := &sinkWorker{}
		require.NoError(t, env.qMan.AddPublisher(ctx, "sink-owner-"+route.ID, topic))
		require.NoError(t, env.qMan.AddSubscriber(ctx, "sink-"+route.ID, topic, sink))

		n := &models.Notification{RouteID: route.ID, RecipientContactID: "c-1", Message: "hi"}
		n.GenID(ctx)
		n.TenantID, n.PartitionID = seededTenantID, seededPartitionID
		require.NoError(t, env.notifications.Create(ctx, n))

		f := &failOn{name: NotificationStatusSaveEvent, n: 1}
		handler := NewNotificationInQueue(ctx, env.qMan, f, env.notifications, env.languages, env.routes, nil, nil)
		id := n.GetID()
		require.NoError(t, handler.Execute(ctx, &id), "the publish happened; nothing to redeliver")
		require.Eventually(t, func() bool { return sink.count() == 1 }, 5*time.Second, 50*time.Millisecond)
	})
}
