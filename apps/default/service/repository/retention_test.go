package repository

import (
	"context"
	"crypto/rand"
	"testing"
	"time"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	internaltests "github.com/antinvestor/service-notification/pkg/tests"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// RetentionSuite covers the retention of notifications on ephemeral routes.
type RetentionSuite struct {
	internaltests.BaseTestSuite
}

func TestRetentionSuite(t *testing.T) {
	suite.Run(t, new(RetentionSuite))
}

const retentionTenant, retentionPartition = "d7tenantretention0000", "d7partretention00000"

type retentionFixture struct {
	ctx  context.Context
	db   pool.Pool
	t    *testing.T
	repo RetentionRepository
}

func (f *retentionFixture) route(name string, ephemeral bool) string {
	f.t.Helper()
	r := &models.Route{Name: name, Mode: models.RouteModeTransceive, RouteType: "chat", Uri: "mem://" + name}
	r.GenID(f.ctx)
	r.TenantID, r.PartitionID = retentionTenant, retentionPartition
	require.NoError(f.t, f.db.DB(f.ctx, false).Create(r).Error)
	if ephemeral { // the model cannot write the column (see models.Route.Ephemeral)
		require.NoError(f.t, f.db.DB(f.ctx, false).Exec("UPDATE routes SET ephemeral = true WHERE id = ?", r.GetID()).Error)
	}
	return r.GetID()
}

// notification stores a notification created age ago with one status, and returns its id.
func (f *retentionFixture) notification(routeID string, age time.Duration, status int32) string {
	f.t.Helper()
	db := f.db.DB(f.ctx, false)
	n := &models.Notification{RouteID: routeID, Message: "hi"}
	n.GenID(f.ctx)
	n.TenantID, n.PartitionID = retentionTenant, retentionPartition
	s := &models.NotificationStatus{NotificationID: n.GetID(), Status: status}
	s.GenID(f.ctx)
	s.TenantID, s.PartitionID = retentionTenant, retentionPartition
	n.StatusID = s.GetID()
	require.NoError(f.t, db.Create(n).Error)
	require.NoError(f.t, db.Create(s).Error)
	at := time.Now().Add(-age)
	require.NoError(f.t, db.Exec("UPDATE notifications SET received_at = ? WHERE id = ?", at, n.GetID()).Error)
	return n.GetID()
}

func (f *retentionFixture) exists(table, column, id string) bool {
	f.t.Helper()
	var count int64
	require.NoError(f.t, f.db.DB(f.ctx, false).Raw("SELECT count(*) FROM "+table+" WHERE "+column+" = ?", id).Scan(&count).Error)
	return count > 0
}

const (
	day    = 24 * time.Hour
	cutoff = 30 * day
)

func (s *RetentionSuite) TestEphemeralRouteRetention() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := migratedPool(t, dep)
		f := &retentionFixture{ctx: ctx, db: dbPool, t: t, repo: NewRetentionRepository(dbPool)}

		ephemeral := f.route("ephemeral-chat", true)
		durable := f.route("durable-chat", false)

		oldDelivered := f.notification(ephemeral, 31*day, 4) // SUCCESSFUL
		oldInProcess := f.notification(ephemeral, 45*day, 2) // inbound never gets past IN_PROCESS
		oldDeleted := f.notification(ephemeral, 40*day, 4)
		require.NoError(t, dbPool.DB(ctx, false).Exec("UPDATE notifications SET deleted_at = now() WHERE id = ?", oldDeleted).Error)
		recent := f.notification(ephemeral, 29*day, 4)
		oldDurable := f.notification(durable, 90*day, 4)
		noRoute := f.notification("", 90*day, 4)
		missingRoute := f.notification("no-such-route", 90*day, 4)

		result, err := f.repo.PurgeEphemeral(ctx, time.Now().Add(-cutoff), 5000)
		require.NoError(t, err)
		require.Equal(t, 3, result.Selected)
		require.Equal(t, 3, result.Notifications)
		require.Equal(t, 3, result.Statuses)

		for _, id := range []string{oldDelivered, oldInProcess, oldDeleted} {
			require.False(t, f.exists("notifications", "id", id), "old row on an ephemeral route is deleted")
			require.False(t, f.exists("notification_statuses", "notification_id", id), "and its statuses")
		}
		for _, id := range []string{recent, oldDurable, noRoute, missingRoute} {
			require.True(t, f.exists("notifications", "id", id), "kept")
			require.True(t, f.exists("notification_statuses", "notification_id", id), "with its statuses")
		}

		again, err := f.repo.PurgeEphemeral(ctx, time.Now().Add(-cutoff), 5000)
		require.NoError(t, err)
		require.Zero(t, again.Selected, "a second run selects nothing")
		require.Zero(t, again.Notifications, "a second run finds nothing")
	})
}

func (s *RetentionSuite) TestEphemeralRetentionIsBounded() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := migratedPool(t, dep)
		f := &retentionFixture{ctx: ctx, db: dbPool, t: t, repo: NewRetentionRepository(dbPool)}
		ephemeral := f.route("ephemeral-chat", true)
		for i := 0; i < 5; i++ {
			f.notification(ephemeral, 40*day, 4)
		}

		var total, selected []int
		for i := 0; i < 4; i++ {
			result, err := f.repo.PurgeEphemeral(ctx, time.Now().Add(-cutoff), 2)
			require.NoError(t, err)
			total = append(total, result.Notifications)
			selected = append(selected, result.Selected)
		}
		require.Equal(t, []int{2, 2, 1, 0}, total)
		require.Equal(t, []int{2, 2, 1, 0}, selected)
	})
}

// The retention queries are served by an index on (route_id, received_at).
func (s *RetentionSuite) TestRetentionIndexesExist() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := migratedPool(t, dep)
		for _, name := range []string{retentionNotificationIndex, retentionStatusIndex} {
			valid, exists, err := indexState(dbPool.DB(SystemScope(ctx, "test"), false), name)
			require.NoError(t, err)
			require.True(t, exists && valid, name)
		}
	})
}

// Retention goes by the time the database stored the row, not by the id, whose time an
// inbound sender chooses: a fresh message with an id dated 1971 survives, and a message
// received long ago is purged even if its id is dated 2100.
func (s *RetentionSuite) TestRetentionIgnoresTheTimeInTheID() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := migratedPool(t, dep)
		f := &retentionFixture{ctx: ctx, db: dbPool, t: t, repo: NewRetentionRepository(dbPool)}
		ephemeral := f.route("ephemeral-chat", true)

		create := func(idTime time.Time) string {
			id := xid.NewWithTime(idTime)
			_, err := rand.Read(id[4:])
			require.NoError(t, err)
			n := &models.Notification{RouteID: ephemeral, Message: "hi"}
			n.ID = id.String()
			n.TenantID, n.PartitionID = retentionTenant, retentionPartition
			require.NoError(t, dbPool.DB(ctx, false).Create(n).Error)
			return n.ID
		}
		past := create(time.Unix(365*24*3600, 0))                     // 1971, received now
		future := create(time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)) // 2100, received 40 days ago
		futureFresh := create(time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC))
		require.NoError(t, dbPool.DB(ctx, false).Exec("UPDATE notifications SET received_at = ? WHERE id = ?",
			time.Now().Add(-40*day), future).Error)

		var received time.Time
		require.NoError(t, dbPool.DB(ctx, false).Raw("SELECT received_at FROM notifications WHERE id = ?", past).Scan(&received).Error)
		require.WithinDuration(t, time.Now(), received, time.Minute, "the database stamps the row, whatever the id says")

		_, err := f.repo.PurgeEphemeral(ctx, time.Now().Add(-cutoff), 5000)
		require.NoError(t, err)
		require.True(t, f.exists("notifications", "id", past), "a fresh message with an id dated 1971 survives")
		require.True(t, f.exists("notifications", "id", futureFresh), "a fresh message with an id dated 2100 survives")
		require.False(t, f.exists("notifications", "id", future), "a message received 40 days ago is purged whatever its id says")
	})
}

// Retiring (soft-deleting) a route that is still marked ephemeral does not stop its old
// traffic being purged, and the limit spans routes.
func (s *RetentionSuite) TestRetentionCoversRetiredRoutesAndSpansRoutes() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := migratedPool(t, dep)
		f := &retentionFixture{ctx: ctx, db: dbPool, t: t, repo: NewRetentionRepository(dbPool)}
		live := f.route("live-chat", true)
		retired := f.route("retired-chat", true)
		require.NoError(t, dbPool.DB(ctx, false).Exec("UPDATE routes SET deleted_at = now() WHERE id = ?", retired).Error)

		f.notification(live, 40*day, 4)
		f.notification(live, 41*day, 4)
		f.notification(retired, 42*day, 4)

		first, err := f.repo.PurgeEphemeral(ctx, time.Now().Add(-cutoff), 2)
		require.NoError(t, err)
		require.Equal(t, 2, first.Notifications, "the limit spans routes")
		second, err := f.repo.PurgeEphemeral(ctx, time.Now().Add(-cutoff), 2)
		require.NoError(t, err)
		require.Equal(t, 1, second.Notifications)
	})
}

// An interrupted build leaves an invalid index; setup drops it and builds it again.
func (s *RetentionSuite) TestInvalidRetentionIndexIsRebuilt() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := migratedPool(t, dep)
		db := dbPool.DB(SystemScope(ctx, "test"), false)
		require.NoError(t, db.Exec("UPDATE pg_index SET indisvalid = false WHERE indexrelid = ?::regclass", retentionNotificationIndex).Error)
		valid, exists, err := indexState(db, retentionNotificationIndex)
		require.NoError(t, err)
		require.True(t, exists)
		require.False(t, valid)

		require.NoError(t, finishRetentionIndexes(ctx, dbPool))
		valid, exists, err = indexState(db, retentionNotificationIndex)
		require.NoError(t, err)
		require.True(t, exists && valid)
	})
}

// The model cannot read or write received_at and ephemeral (so an old schema keeps
// working); the migration still gives them their NOT NULL and default.
func (s *RetentionSuite) TestAddedColumnsKeepTheirDefaultsAndNotNull() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := migratedPool(t, dep)
		for _, c := range []struct{ table, column, defaultLike string }{
			{"notifications", "received_at", "now()"},
			{"routes", "ephemeral", "false"},
		} {
			var row struct {
				IsNullable    string
				ColumnDefault string
			}
			require.NoError(t, dbPool.DB(ctx, true).Raw(`SELECT is_nullable, column_default FROM information_schema.columns
				WHERE table_name = ? AND column_name = ?`, c.table, c.column).Scan(&row).Error)
			require.Equal(t, "NO", row.IsNullable, c.column)
			require.Contains(t, row.ColumnDefault, c.defaultLike, c.column)
		}
	})
}

// A route unmarked between the selection and the delete keeps its rows (and statuses).
func (s *RetentionSuite) TestRouteUnmarkedBeforeTheDeleteKeepsItsRows() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := migratedPool(t, dep)
		f := &retentionFixture{ctx: ctx, db: dbPool, t: t}
		route := f.route("chat-unmarked", true)
		id := f.notification(route, 40*day, 4)

		repo := &retentionRepository{pool: dbPool, beforeDelete: func() {
			require.NoError(t, dbPool.DB(ctx, false).Exec("UPDATE routes SET ephemeral = false WHERE id = ?", route).Error)
		}}
		result, err := repo.PurgeEphemeral(ctx, time.Now().Add(-cutoff), 5000)
		require.NoError(t, err)
		require.Equal(t, 1, result.Selected)
		require.Zero(t, result.Notifications)
		require.True(t, f.exists("notifications", "id", id), "kept")
		require.True(t, f.exists("notification_statuses", "notification_id", id), "with its statuses")
	})
}
