package repository

import (
	"context"
	"testing"
	"time"

	aconfig "github.com/antinvestor/service-notification/apps/default/config"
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
