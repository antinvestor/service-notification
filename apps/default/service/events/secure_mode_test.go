package events

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	aconfig "github.com/antinvestor/service-notification/apps/default/config"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	internaltests "github.com/antinvestor/service-notification/pkg/tests"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
)

func newTestService(ctx context.Context, t *testing.T, ds data.DSN, opts ...frame.Option) (context.Context, *frame.Service) {
	t.Helper()
	cfg, err := config.FromEnv[aconfig.NotificationConfig]()
	require.NoError(t, err)
	cfg.DatabaseMigrate = true
	cfg.RunServiceSecurely = false
	cfg.ServerPort = ""
	cfg.DatabasePrimaryURL = []string{ds.String()}
	cfg.DatabaseReplicaURL = []string{ds.String()}
	ctx, svc := frame.NewServiceWithContext(ctx, append([]frame.Option{frame.WithConfig(&cfg)},
		append(opts, frame.WithDatastore(), frametests.WithNoopDriver())...)...)
	t.Cleanup(func() { internaltests.StopWhenIdle(svc) })
	svc.Init(ctx)
	return ctx, svc
}

// In hybrid tenancy mode, run as a table owner that is neither superuser nor BYPASSRLS
// (the deployed shape), the migrations (first and repeated runs) and the routing
// sweeper must work: every connection they use carries a system principal.
func (s *SaveOrderingSuite) Test_MigrateAndSweepInHybridMode() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx := t.Context()
		res := dep.ByIsDatabase(ctx)
		superDS, cleanup, err := res.GetRandomisedDS(ctx, dep.Prefix())
		require.NoError(t, err)
		t.Cleanup(func() { cleanup(ctx) })

		parsed, err := url.Parse(superDS.String())
		require.NoError(t, err)
		dbName := strings.TrimPrefix(parsed.Path, "/")
		role := "owner_" + strings.ToLower(util.RandomAlphaNumericString(8))
		password := util.RandomAlphaNumericString(16)

		superCtx, super := newTestService(ctx, t, superDS)
		superDB := super.DatastoreManager().GetPool(superCtx, datastore.DefaultPoolName).DB(superCtx, false)
		for _, stmt := range []string{
			fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s' NOSUPERUSER NOBYPASSRLS", role, password),
			fmt.Sprintf("ALTER DATABASE %s OWNER TO %s", dbName, role),
			fmt.Sprintf("ALTER SCHEMA public OWNER TO %s", role),
		} {
			require.NoError(t, superDB.Exec(stmt).Error, stmt)
		}

		ownerDS, err := superDS.WithUserAndPassword(role, password)
		require.NoError(t, err)
		hybridOptions := []frame.Option{
			frame.WithTenancySecurityMode(tenancy.ModeHybrid),
			frame.WithSystemPrincipalAllowGlobal(repository.SystemPrincipalService),
		}
		// Each setup Job is its own process, so each migration runs in its own service.
		// (Within one process a second migration waits about 3 minutes: frame v3.0.1
		// releases its migration advisory lock with context.Background(), which loses the
		// migration elevation in hybrid mode, so the unlock fails and the lock stays on
		// the pinned session until the pool closes.)
		firstCtx, first := newTestService(ctx, t, ownerDS, hybridOptions...)
		require.NoError(t, repository.Migrate(firstCtx, first.DatastoreManager(), "../../migrations/0001"),
			"first migration")
		internaltests.StopWhenIdle(first)

		hybridCtx, hybrid := newTestService(ctx, t, ownerDS, hybridOptions...)
		require.NoError(t, repository.Migrate(hybridCtx, hybrid.DatastoreManager(), "../../migrations/0001"),
			"repeated migration (columns added to an existing table)")
		require.NoError(t, hybrid.Run(hybridCtx, ""))

		// A notification whose routing claim lapsed, in a partition.
		dbPool := hybrid.DatastoreManager().GetPool(hybridCtx, datastore.DefaultPoolName)
		seed := repository.SystemScope(hybridCtx, "test seed")
		old := time.Now().Add(-DefaultRoutingClaimTimeout - time.Minute)
		id := util.IDString()
		require.NoError(t, dbPool.DB(seed, false).Exec(`INSERT INTO notifications
			(id, tenant_id, partition_id, created_at, modified_at, version, state, released_at, out_bound,
			 routing_claimed, routing_claimed_at, routing_attempts)
			VALUES (?, ?, ?, now(), now(), 1, 0, ?, true, true, ?, 1)`,
			id, seededTenantID, seededPartitionID, old, old).Error)

		notifications := repository.NewNotificationRepository(hybridCtx, dbPool, hybrid.WorkManager())
		rec := &recordingEvents{}
		routed, err := NewRoutingSweeper(rec, notifications, DefaultRoutingClaimTimeout).Sweep(hybridCtx)
		require.NoError(t, err)
		require.Equal(t, 1, routed)
		require.Equal(t, 1, countID(rec, id))
	})
}
