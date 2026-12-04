package repository

import (
	"context"
	"testing"
	"time"

	aconfig "github.com/antinvestor/service-notification/apps/default/config"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	internaltests "github.com/antinvestor/service-notification/pkg/tests"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type MigrateColumnsSuite struct {
	internaltests.BaseTestSuite
}

func TestMigrateColumnsSuite(t *testing.T) {
	suite.Run(t, new(MigrateColumnsSuite))
}

func (s *MigrateColumnsSuite) migrated(t *testing.T, dep *definition.DependencyOption) (context.Context, pool.Pool) {
	return migratedPool(t, dep)
}

// migratedPool starts the service on a fresh database, migrates it and returns the
// migration pool, which connects as the database owner.
func migratedPool(t *testing.T, dep *definition.DependencyOption) (context.Context, pool.Pool) {
	t.Helper()
	ctx := t.Context()
	cfg, err := config.FromEnv[aconfig.NotificationConfig]()
	require.NoError(t, err)
	cfg.DatabaseMigrate = true
	cfg.RunServiceSecurely = false
	cfg.ServerPort = ""

	testDS, cleanup, err := dep.ByIsDatabase(ctx).GetRandomisedDS(ctx, dep.Prefix())
	require.NoError(t, err)
	t.Cleanup(func() { cleanup(ctx) })
	cfg.DatabasePrimaryURL = []string{testDS.String()}
	cfg.DatabaseReplicaURL = []string{testDS.String()}

	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithConfig(&cfg), frame.WithDatastore(), frametests.WithNoopDriver())
	t.Cleanup(func() { internaltests.StopWhenIdle(svc) })
	svc.Init(ctx)
	require.NoError(t, Migrate(ctx, svc.DatastoreManager(), "../../migrations/0001"))
	return ctx, svc.DatastoreManager().GetPool(ctx, datastore.DefaultMigrationPoolName)
}

func columnExists(ctx context.Context, t *testing.T, dbPool pool.Pool, name string) bool {
	t.Helper()
	var n int64
	require.NoError(t, dbPool.DB(ctx, false).Raw(`SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'notifications' AND column_name = ?`, name).Scan(&n).Error)
	return n == 1
}

// attachments_trusted is added in the step that runs before AutoMigrate under a lock
// timeout, so AutoMigrate never issues an ALTER on notifications that could queue
// behind a long lock without one.
func (s *MigrateColumnsSuite) Test_AttachmentsTrustedAddedUnderLockTimeout() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := s.migrated(t, dep)
		db := dbPool.DB(ctx, false)

		var column struct {
			DataType      string
			IsNullable    string
			ColumnDefault string
		}
		require.NoError(t, db.Raw(`SELECT data_type, is_nullable, column_default FROM information_schema.columns
			WHERE table_name = 'notifications' AND column_name = 'attachments_trusted'`).Scan(&column).Error)
		require.Equal(t, "boolean", column.DataType)
		require.Equal(t, "NO", column.IsNullable)
		require.Equal(t, "false", column.ColumnDefault)

		require.NoError(t, db.Exec(`ALTER TABLE notifications DROP COLUMN attachments_trusted`).Error)
		require.NoError(t, addNotificationColumns(ctx, dbPool))
		require.True(t, columnExists(ctx, t, dbPool, "attachments_trusted"), "added before AutoMigrate")

		require.NoError(t, db.Exec(`ALTER TABLE notifications DROP COLUMN attachments_trusted`).Error)
		holder := db.Begin()
		require.NoError(t, holder.Exec(`SELECT count(*) FROM notifications`).Error)
		defer holder.Rollback()

		started := time.Now()
		err := addNotificationColumns(ctx, dbPool)
		require.Error(t, err, "gives up while the table is locked")
		require.Less(t, time.Since(started), 30*time.Second, "bounded by the lock timeout")
		require.False(t, columnExists(ctx, t, dbPool, "attachments_trusted"))
	})
}

func columnWidth(ctx context.Context, t *testing.T, dbPool pool.Pool, name string) int {
	t.Helper()
	var width int
	require.NoError(t, dbPool.DB(ctx, false).Raw(`SELECT coalesce(character_maximum_length, 0) FROM information_schema.columns
		WHERE table_name = 'notifications' AND column_name = ?`, name).Scan(&width).Error)
	return width
}

// notification_type was varchar(10); billing's "billing_document" did not fit. Migrate
// widens it on an existing table (under the lock timeout, before AutoMigrate), keeps the
// rows, and is a no-op once widened.
func (s *MigrateColumnsSuite) Test_NotificationTypeWidenedOnExistingTable() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := s.migrated(t, dep)
		db := dbPool.DB(ctx, false)
		require.Equal(t, models.MaxNotificationType, columnWidth(ctx, t, dbPool, "notification_type"), "fresh database")

		// A table created before the fix.
		require.NoError(t, db.Exec(`ALTER TABLE notifications ALTER COLUMN notification_type TYPE varchar(10)`).Error)
		require.NoError(t, db.Exec(`INSERT INTO notifications (id, notification_type) VALUES ('old-row', 'email')`).Error)

		require.NoError(t, addNotificationColumns(ctx, dbPool))
		require.Equal(t, models.MaxNotificationType, columnWidth(ctx, t, dbPool, "notification_type"))
		var kept string
		require.NoError(t, db.Raw(`SELECT notification_type FROM notifications WHERE id = 'old-row'`).Scan(&kept).Error)
		require.Equal(t, "email", kept)
		require.NoError(t, db.Exec(`INSERT INTO notifications (id, notification_type) VALUES ('billing', 'billing_document')`).Error)

		require.NoError(t, addNotificationColumns(ctx, dbPool), "idempotent")
		require.Equal(t, models.MaxNotificationType, columnWidth(ctx, t, dbPool, "notification_type"))
	})
}

// The lengths Send validates match the migrated columns, so a value that passes
// validation always fits and one that fails never would.
func (s *MigrateColumnsSuite) Test_NotificationFieldLimitsMatchColumns() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := s.migrated(t, dep)
		for column, limit := range models.NotificationColumnLimits() {
			require.Equal(t, limit, columnWidth(ctx, t, dbPool, column), column)
		}
	})
}
