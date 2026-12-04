package events

import (
	"context"
	"strings"
	"sync/atomic"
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
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
)

// countingSave is the save handler, counting its deliveries.
type countingSave struct {
	*NotificationSave
	calls atomic.Int32
}

func (c *countingSave) Execute(ctx context.Context, payload any) error {
	c.calls.Add(1)
	return c.NotificationSave.Execute(ctx, payload)
}

// Through the real events queue (mempubsub, which redelivers a Nack at once, as
// JetStream did in production): an unstorable notification is handled once and recorded
// as failed, not redelivered forever; billing's notification is stored.
func (s *SaveOrderingSuite) Test_SaveQueueTerminatesPoisonMessages() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx := t.Context()
		cfg, err := config.FromEnv[aconfig.NotificationConfig]()
		require.NoError(t, err)
		cfg.DatabaseMigrate = true
		cfg.RunServiceSecurely = false
		cfg.ServerPort = ""
		queueName := "poison-" + util.IDString()
		cfg.EventsQueueName = queueName
		cfg.EventsQueueURL = "mem://" + queueName

		testDS, cleanup, err := dep.ByIsDatabase(ctx).GetRandomisedDS(ctx, dep.Prefix())
		require.NoError(t, err)
		t.Cleanup(func() { cleanup(ctx) })
		cfg.DatabasePrimaryURL = []string{testDS.String()}
		cfg.DatabaseReplicaURL = []string{testDS.String()}

		ctx, svc := frame.NewServiceWithContext(ctx, frame.WithConfig(&cfg), frame.WithDatastore(), frametests.WithNoopDriver())
		t.Cleanup(func() { internaltests.StopWhenIdle(svc) })
		require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), "../../migrations/0001"))

		dbPool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
		notifications := repository.NewNotificationRepository(ctx, dbPool, svc.WorkManager())
		statuses := repository.NewNotificationStatusRepository(ctx, dbPool, svc.WorkManager())
		// Routing is not under test: record its emits instead of running it.
		save := &countingSave{NotificationSave: NewNotificationSave(ctx, &recordingEvents{}, notifications, statuses)}
		svc.Init(ctx, frame.WithRegisterEvents(save))
		require.NoError(t, svc.Run(ctx, ""))

		poison := released(outboundNotification(ctx))
		poison.NotificationType = strings.Repeat("t", models.MaxNotificationType+1)
		require.NoError(t, svc.EventsManager().Emit(ctx, NotificationSaveEvent, poison))

		require.Eventually(t, func() bool {
			st, getErr := statuses.GetByID(ctx, models.FailedSaveStatusID(poison.GetID()))
			return getErr == nil && st.Status == int32(commonv1.STATUS_FAILED)
		}, 20*time.Second, 50*time.Millisecond, "the failure is recorded")
		time.Sleep(2 * time.Second) // a Nack would have been redelivered many times by now
		require.Equal(t, int32(1), save.calls.Load(), "a permanent failure is not redelivered")

		billing := released(outboundNotification(ctx))
		billing.NotificationType = "billing_document"
		require.NoError(t, svc.EventsManager().Emit(ctx, NotificationSaveEvent, billing))
		require.Eventually(t, func() bool {
			stored, getErr := notifications.GetByID(ctx, billing.GetID())
			return getErr == nil && stored.NotificationType == "billing_document"
		}, 20*time.Second, 50*time.Millisecond, "billing's notification is stored")
		require.Equal(t, int32(2), save.calls.Load())
	})
}
