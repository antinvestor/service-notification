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
	r := &models.Route{Name: name, Mode: models.RouteModeTransceive, RouteType: "chat", Uri: "mem://" + name, Ephemeral: ephemeral}
	r.GenID(f.ctx)
	r.TenantID, r.PartitionID = retentionTenant, retentionPartition
	require.NoError(f.t, f.db.DB(f.ctx, false).Create(r).Error)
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
	require.NoError(f.t, db.Exec("UPDATE notifications SET created_at = ? WHERE id = ?", at, n.GetID()).Error)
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

		var total []int
		for i := 0; i < 4; i++ {
			result, err := f.repo.PurgeEphemeral(ctx, time.Now().Add(-cutoff), 2)
			require.NoError(t, err)
			total = append(total, result.Notifications)
		}
		require.Equal(t, []int{2, 2, 1, 0}, total)
	})
}

// The retention queries are served by an index on (route_id, created_at).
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

// created_at comes from the id a row is created with (Frame derives it), so an id whose
// time is the message's own keeps a fresh inbound message out of the purge, and an id
// minted for an old one lets it go. The id's remaining bytes do not matter.
func (s *RetentionSuite) TestCreatedAtComesFromTheIDTime() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := migratedPool(t, dep)
		f := &retentionFixture{ctx: ctx, db: dbPool, t: t, repo: NewRetentionRepository(dbPool)}
		ephemeral := f.route("ephemeral-chat", true)

		create := func(at time.Time) string {
			id := xid.NewWithTime(at)
			_, err := rand.Read(id[4:]) // the part an integration derives by hashing
			require.NoError(t, err)
			n := &models.Notification{RouteID: ephemeral, Message: "hi"}
			n.ID = id.String()
			n.TenantID, n.PartitionID = retentionTenant, retentionPartition
			require.NoError(t, dbPool.DB(ctx, false).Create(n).Error)
			return n.ID
		}
		fresh, old := create(time.Now()), create(time.Now().Add(-40*day))

		_, err := f.repo.PurgeEphemeral(ctx, time.Now().Add(-cutoff), 5000)
		require.NoError(t, err)
		require.True(t, f.exists("notifications", "id", fresh), "a fresh message survives")
		require.False(t, f.exists("notifications", "id", old), "an old one is purged")
	})
}
