package main

import (
	"testing"

	aconfig "github.com/antinvestor/service-notification/apps/default/config"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"
)

// An unreachable database at startup must surface as an error naming the cause, not a
// nil-pointer panic while the repositories are built.
func TestRequireDatastoreUnreachable(t *testing.T) {
	cfg, err := config.FromEnv[aconfig.NotificationConfig]()
	require.NoError(t, err)
	cfg.RunServiceSecurely = false
	cfg.ServerPort = ""
	unreachable := "postgres://ant:secret@127.0.0.1:1/notification?sslmode=disable&connect_timeout=1"
	cfg.DatabasePrimaryURL = []string{unreachable}
	cfg.DatabaseReplicaURL = []string{unreachable}

	ctx, svc := frame.NewServiceWithContext(t.Context(), frame.WithConfig(&cfg), frame.WithDatastore(), frametests.WithNoopDriver())
	defer svc.Stop(ctx)

	require.NotPanics(t, func() {
		dbPool, poolErr := requireDatastore(ctx, svc)
		require.Error(t, poolErr)
		require.Nil(t, dbPool)
		require.Contains(t, poolErr.Error(), "database")
		require.NotContains(t, poolErr.Error(), "secret", "the error must not leak the DSN password")
	})
}
