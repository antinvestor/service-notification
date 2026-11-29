package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
)

// requireDatastore returns the default pool once it holds a connection. Frame records a
// failed connection as a startup error and leaves the pool empty; building repositories
// on an empty pool dereferences a nil connection, so startup stops here with the cause
// instead. The process exits non-zero and the orchestrator restarts it with back-off,
// which is the retry: an empty pool does not reconnect on its own.
func requireDatastore(ctx context.Context, svc *frame.Service) (pool.Pool, error) {
	if manager := svc.DatastoreManager(); manager != nil {
		if dbPool := manager.GetPool(ctx, datastore.DefaultPoolName); dbPool != nil && dbPool.DB(ctx, false) != nil {
			return dbPool, nil
		}
	}

	cause := errors.Join(svc.GetStartupErrors()...)
	if cause == nil {
		cause = errors.New("no database connection is configured (DATABASE_URL)")
	}
	return nil, fmt.Errorf("database unavailable at startup: %w", cause)
}
