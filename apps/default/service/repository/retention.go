package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/datastore/pool"
	"gorm.io/gorm"
)

const (
	retentionNotificationIndex = "idx_notifications_route_received"
	retentionStatusIndex       = "idx_notification_statuses_notification_id"
)

// PurgeResult counts the rows a retention run deleted.
type PurgeResult struct {
	// Selected is how many expired notifications the batch found. It can exceed
	// Notifications when an overlapping run deleted some first; whether work remains is
	// judged on it, not on what this run deleted.
	Selected      int
	Notifications int
	Statuses      int
}

// RetentionRepository deletes the old notifications of ephemeral routes.
type RetentionRepository interface {
	// PurgeEphemeral deletes up to limit notifications received (stored by the database) before olderThan on routes
	// marked ephemeral, with their statuses, whatever their state. Notifications on other
	// routes, with no route or with an unknown route are never touched. It works across
	// tenants and partitions (a system principal) and may be repeated: a run that finds
	// nothing deletes nothing.
	PurgeEphemeral(ctx context.Context, olderThan time.Time, limit int) (PurgeResult, error)
}

type retentionRepository struct {
	pool pool.Pool
	// beforeDelete, if set, runs between selecting the ids and deleting them (tests).
	beforeDelete func()
}

// NewRetentionRepository returns the repository over dbPool.
func NewRetentionRepository(dbPool pool.Pool) RetentionRepository {
	return &retentionRepository{pool: dbPool}
}

func (r *retentionRepository) PurgeEphemeral(ctx context.Context, olderThan time.Time, limit int) (PurgeResult, error) {
	var result PurgeResult
	if limit <= 0 {
		return result, nil
	}
	db := r.pool.DB(SystemScope(ctx, "ephemeral route retention"), false)
	if db == nil {
		return result, errors.New("datastore has no writable connection")
	}

	// Age is the time the database stored the row (received_at), never created_at: Frame
	// derives created_at from the id, and an inbound id is chosen by the sender.
	// Ids first, so the delete touches a bounded set. The ephemeral routes are few, so
	// they are listed and each is read through the (route_id, received_at) index in age
	// order up to what is left of the limit, instead of sorting the whole backlog with a
	// join. A soft-deleted route that is still marked ephemeral keeps being purged: the
	// mark says its traffic is not a record, and retiring the route does not change that.
	// Soft-deleted notifications are included on purpose.
	var routeIDs []string
	if err := db.Raw("SELECT id FROM routes WHERE ephemeral ORDER BY id").Scan(&routeIDs).Error; err != nil {
		return result, fmt.Errorf("select ephemeral routes: %w", err)
	}
	ids := make([]string, 0, limit)
	for _, routeID := range routeIDs {
		var batchIDs []string
		err := db.Raw(`SELECT id FROM notifications WHERE route_id = ? AND received_at < ?
			ORDER BY received_at LIMIT ?`, routeID, olderThan, limit-len(ids)).Scan(&batchIDs).Error
		if err != nil {
			return result, fmt.Errorf("select expired notifications of route %s: %w", routeID, err)
		}
		ids = append(ids, batchIDs...)
		if len(ids) >= limit {
			break
		}
	}
	if len(ids) == 0 {
		return result, nil
	}

	if r.beforeDelete != nil {
		r.beforeDelete()
	}

	// Children before parents, in one transaction: a failure leaves both for the next run.
	err := db.Transaction(func(tx *gorm.DB) error {
		// The ephemeral mark is checked again here, against the routes table itself, not the
		// list read at selection: a route unmarked since then keeps its rows.
		statuses := tx.Exec(`DELETE FROM notification_statuses WHERE notification_id IN
			(SELECT id FROM notifications WHERE id IN ? AND route_id IN (SELECT id FROM routes WHERE ephemeral))`, ids)
		if statuses.Error != nil {
			return fmt.Errorf("delete statuses: %w", statuses.Error)
		}
		notifications := tx.Exec("DELETE FROM notifications WHERE id IN ? AND route_id IN (SELECT id FROM routes WHERE ephemeral)", ids)
		if notifications.Error != nil {
			return fmt.Errorf("delete notifications: %w", notifications.Error)
		}
		result = PurgeResult{Selected: len(ids), Notifications: int(notifications.RowsAffected), Statuses: int(statuses.RowsAffected)}
		return nil
	})
	if err != nil {
		return PurgeResult{}, err
	}
	return result, nil
}

// finishRetentionIndexes builds the indexes the retention job relies on, outside the
// migration transaction and while the service keeps running (CREATE INDEX CONCURRENTLY).
// A valid index means done. An invalid one is what an interrupted build leaves behind: it
// is dropped and built again from the start (a build is not resumable), but only after
// checking again that it is still invalid and that no other session is building it, so
// two overlapping setup runs do not drop each other's work. The build reads the whole
// table: on a large one the migrate job needs a long deadline (see the retention report).
func finishRetentionIndexes(ctx context.Context, dbPool pool.Pool) error {
	db := dbPool.DB(SystemScope(ctx, "retention indexes"), false)
	if db == nil {
		return errors.New("datastore has no writable connection")
	}
	for _, index := range []struct{ name, on string }{
		{retentionNotificationIndex, "notifications (route_id, received_at)"},
		{retentionStatusIndex, "notification_statuses (notification_id)"},
	} {
		valid, exists, err := indexState(db, index.name)
		if err != nil {
			return err
		}
		if valid {
			continue
		}
		if exists {
			if err = dropInvalidIndex(db, index.name); err != nil {
				return err
			}
		}
		if err = db.Exec("CREATE INDEX CONCURRENTLY IF NOT EXISTS " + index.name + " ON " + index.on).Error; err != nil {
			return fmt.Errorf("creating %s: %w", index.name, err)
		}
	}
	return nil
}

// dropInvalidIndex drops name if nobody is building it and it is still invalid. The
// activity check comes first and validity last, right before the drop: a build that
// finishes between the two checks is then seen as valid and kept.
func dropInvalidIndex(db *gorm.DB, name string) error {
	var building int64
	err := db.Raw(`SELECT count(*) FROM pg_stat_activity
		WHERE pid <> pg_backend_pid() AND state <> 'idle' AND query ILIKE ?`,
		"%create index concurrently%"+name+"%").Scan(&building).Error
	if err != nil {
		return fmt.Errorf("checking for a build of %s: %w", name, err)
	}
	if building > 0 {
		return fmt.Errorf("%s is being built by another session; run setup again when it finishes", name)
	}
	if valid, exists, stateErr := indexState(db, name); stateErr != nil {
		return stateErr
	} else if valid || !exists {
		return nil // finished, or gone, since we looked
	}
	if err = db.Exec("DROP INDEX CONCURRENTLY IF EXISTS " + name).Error; err != nil {
		return fmt.Errorf("dropping invalid %s: %w", name, err)
	}
	return nil
}
