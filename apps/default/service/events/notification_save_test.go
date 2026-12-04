package events

import (
	"context"
	"errors"
	"fmt"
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
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// SaveOrderingSuite covers persistence under redelivery and out-of-order status events.
type SaveOrderingSuite struct {
	internaltests.BaseTestSuite
}

func TestSaveOrderingSuite(t *testing.T) {
	suite.Run(t, new(SaveOrderingSuite))
}

type saveRepos struct {
	notifications repository.NotificationRepository
	statuses      repository.NotificationStatusRepository
	routes        repository.RouteRepository
	optOuts       repository.OptOutRepository
	templates     repository.TemplateRepository
	// migrate runs the service migrations again.
	migrate func() error
	// owner connects as the database owner, for schema changes.
	owner pool.Pool
}

func (s *SaveOrderingSuite) createRepos(t *testing.T, depOpts *definition.DependencyOption) (context.Context, saveRepos) {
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

	return ctx, saveRepos{
		notifications: repository.NewNotificationRepository(ctx, dbPool, svc.WorkManager()),
		statuses:      repository.NewNotificationStatusRepository(ctx, dbPool, svc.WorkManager()),
		routes:        repository.NewRouteRepository(ctx, dbPool, svc.WorkManager()),
		optOuts:       repository.NewOptOutRepository(ctx, dbPool, svc.WorkManager()),
		templates:     repository.NewTemplateRepository(ctx, dbPool, svc.WorkManager()),
		migrate: func() error {
			return repository.Migrate(ctx, svc.DatastoreManager(), "../../migrations/0001")
		},
		owner: svc.DatastoreManager().GetPool(ctx, datastore.DefaultMigrationPoolName),
	}
}

// failingEvents fails the first failures emits, then records like recordingEvents.
type failingEvents struct {
	recordingEvents
	mu       sync.Mutex
	failures int
}

func (f *failingEvents) Emit(ctx context.Context, name string, payload any) error {
	f.mu.Lock()
	if f.failures > 0 {
		f.failures--
		f.mu.Unlock()
		return errors.New("queue unavailable")
	}
	f.mu.Unlock()
	return f.recordingEvents.Emit(ctx, name, payload)
}

func outboundNotification(ctx context.Context) *models.Notification {
	n := &models.Notification{OutBound: true, RecipientContactID: "contact-1", Message: "123456"}
	n.GenID(ctx)
	n.TenantID = seededTenantID
	n.PartitionID = seededPartitionID
	return n
}

func released(n *models.Notification) *models.Notification {
	now := time.Now()
	n.ReleasedAt = &now
	return n
}

// The save handler must persist the notification and its initial status before routing
// starts, so the routing and delivery steps never see a notification without a status.
func (s *SaveOrderingSuite) Test_SavePersistsInitialStatusBeforeRouting() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)

		n := released(outboundNotification(ctx))
		rec := &recordingEvents{}
		handler := NewNotificationSave(ctx, rec, repos.notifications, repos.statuses)
		require.NoError(t, handler.Execute(ctx, n))

		require.Len(t, rec.emitted[NotificationOutRouteEvent], 1, "a released send is routed once")
		require.Empty(t, rec.emitted[NotificationStatusSaveEvent], "the initial status is saved in line, not as an event")

		saved, err := repos.notifications.GetByID(ctx, n.GetID())
		require.NoError(t, err)
		require.Equal(t, models.InitialStatusID(n.GetID()), saved.StatusID)

		status, err := repos.statuses.GetByID(ctx, saved.StatusID)
		require.NoError(t, err)
		require.Equal(t, n.GetID(), status.NotificationID)
		require.Equal(t, int32(commonv1.STATE_CREATED), status.State)
		require.Equal(t, int32(commonv1.STATUS_QUEUED), status.Status)
	})
}

// A redelivered save resumes routing while the notification has not progressed, and is a
// no-op once routing has moved it on.
func (s *SaveOrderingSuite) Test_SaveRedelivery() {
	tests := []struct {
		name        string
		progress    bool
		wantRouting int
	}{
		{name: "routing emit failed: redelivery routes it", progress: false, wantRouting: 1},
		{name: "already routed: redelivery does not route again", progress: true, wantRouting: 0},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				n := released(outboundNotification(ctx))

				first := &failingEvents{failures: 1}
				err := NewNotificationSave(ctx, first, repos.notifications, repos.statuses).Execute(ctx, n)
				require.Error(t, err, "the failed routing emit must nack the save")

				if tt.progress {
					stored, getErr := repos.notifications.GetByID(ctx, n.GetID())
					require.NoError(t, getErr)
					// A routing step ran and marked it routed.
					_, marked, markErr := repos.notifications.MarkRouted(ctx, stored.GetID(), nil)
					require.NoError(t, markErr)
					require.True(t, marked)
				}

				redelivered := &recordingEvents{}
				require.NoError(t, NewNotificationSave(ctx, redelivered, repos.notifications, repos.statuses).Execute(ctx, redeliveredNotification(n)))
				require.Len(t, redelivered.emitted[NotificationOutRouteEvent], tt.wantRouting)
			})
		}
	})
}

func newStatus(ctx context.Context, n *models.Notification, state commonv1.STATE, status commonv1.STATUS, externalID string) *models.NotificationStatus {
	st := &models.NotificationStatus{
		NotificationID: n.GetID(),
		State:          int32(state),
		Status:         int32(status),
		ExternalID:     externalID,
		Extra:          data.JSONMap{},
	}
	st.GenID(ctx)
	return st
}

// Status events arrive late, out of order and more than once. The notification must end
// on the furthest status reached, never regress to an earlier one.
func (s *SaveOrderingSuite) Test_StatusPointerNeverRegresses() {
	type step struct {
		state  commonv1.STATE
		status commonv1.STATUS
		extID  string
		repeat int // index of an earlier step to redeliver instead
	}
	routed := step{state: commonv1.STATE_ACTIVE, status: commonv1.STATUS_QUEUED, repeat: -1}
	inProcess := step{state: commonv1.STATE_ACTIVE, status: commonv1.STATUS_IN_PROCESS, repeat: -1}
	success := step{state: commonv1.STATE_ACTIVE, status: commonv1.STATUS_SUCCESSFUL, repeat: -1}
	failed := step{state: commonv1.STATE_INACTIVE, status: commonv1.STATUS_FAILED, repeat: -1}
	initial := step{state: commonv1.STATE_CREATED, status: commonv1.STATUS_QUEUED, repeat: -1}
	redeliver := func(i int) step { return step{repeat: i} }

	tests := []struct {
		name     string
		steps    []step
		wantStep int
		wantExt  string
	}{
		{name: "in order", steps: []step{routed, inProcess, success}, wantStep: 2},
		{name: "late initial status after routing", steps: []step{routed, initial}, wantStep: 0},
		{name: "routing status after delivery started", steps: []step{inProcess, routed}, wantStep: 0},
		{name: "redelivered in-process after success", steps: []step{inProcess, success, redeliver(0)}, wantStep: 1},
		{name: "redelivered current status", steps: []step{routed, redeliver(0)}, wantStep: 0},
		{name: "late failure report after success keeps success", steps: []step{success, failed}, wantStep: 0},
		{name: "success after failure", steps: []step{failed, success}, wantStep: 1},
		{name: "stale status still records the provider id",
			steps:    []step{success, {state: commonv1.STATE_ACTIVE, status: commonv1.STATUS_IN_PROCESS, extID: "prov-1", repeat: -1}},
			wantStep: 0, wantExt: "prov-1"},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				n := released(outboundNotification(ctx))
				require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))

				handler := NewNotificationStatusSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses)
				var applied []*models.NotificationStatus
				for _, st := range tt.steps {
					var status *models.NotificationStatus
					if st.repeat >= 0 {
						status = redeliveredStatus(applied[st.repeat])
					} else {
						status = newStatus(ctx, n, st.state, st.status, st.extID)
					}
					require.NoError(t, handler.Execute(ctx, status))
					applied = append(applied, status)
				}

				saved, err := repos.notifications.GetByID(ctx, n.GetID())
				require.NoError(t, err)
				want := applied[tt.wantStep]
				require.Equal(t, want.GetID(), saved.StatusID)
				require.Equal(t, want.State, saved.State)
				require.Equal(t, tt.wantExt, saved.ExternalID)

				history, err := repos.statuses.GetByNotificationID(ctx, n.GetID())
				require.NoError(t, err)
				require.Len(t, history, len(distinctIDs(applied))+1, "every status is kept as history")
			})
		}
	})
}

// Concurrent status events for one notification converge on the furthest status instead
// of the last writer, and none of them fails.
func (s *SaveOrderingSuite) Test_ConcurrentStatusSavesConverge() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)

		n := released(outboundNotification(ctx))
		require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))
		handler := NewNotificationStatusSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses)

		final := newStatus(ctx, n, commonv1.STATE_ACTIVE, commonv1.STATUS_SUCCESSFUL, "")
		statuses := []*models.NotificationStatus{final}
		for range 5 {
			statuses = append(statuses, newStatus(ctx, n, commonv1.STATE_ACTIVE, commonv1.STATUS_IN_PROCESS, ""))
		}

		var wg sync.WaitGroup
		errs := make(chan error, len(statuses))
		for _, st := range statuses {
			wg.Go(func() { errs <- handler.Execute(ctx, st) })
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}

		saved, err := repos.notifications.GetByID(ctx, n.GetID())
		require.NoError(t, err)
		require.Equal(t, final.GetID(), saved.StatusID, fmt.Sprintf("want success status, got %s", saved.StatusID))
	})
}

// The queue redelivers a payload as it was serialised at emit time, before any save
// assigned it a version.
func redeliveredNotification(n *models.Notification) *models.Notification {
	c := *n
	c.Version = 0
	return &c
}

func redeliveredStatus(st *models.NotificationStatus) *models.NotificationStatus {
	c := *st
	c.Version = 0
	return &c
}

func distinctIDs(statuses []*models.NotificationStatus) map[string]struct{} {
	out := map[string]struct{}{}
	for _, st := range statuses {
		out[st.GetID()] = struct{}{}
	}
	return out
}
