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
	retentionNotificationIndex = "idx_notifications_route_created"
	retentionStatusIndex       = "idx_notification_statuses_notification_id"
)

// PurgeResult counts the rows a retention run deleted.
type PurgeResult struct {
	Notifications int
	Statuses      int
}

// RetentionRepository deletes the old notifications of ephemeral routes.
type RetentionRepository interface {
	// PurgeEphemeral deletes up to limit notifications created before olderThan on routes
	// marked ephemeral, with their statuses, whatever their state. Notifications on other
	// routes, with no route or with an unknown route are never touched. It works across
	// tenants and partitions (a system principal) and may be repeated: a run that finds
	// nothing deletes nothing.
	PurgeEphemeral(ctx context.Context, olderThan time.Time, limit int) (PurgeResult, error)
}

type retentionRepository struct {
	pool pool.Pool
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

	// Ids first, so the deletes touch a bounded set and the select can use the
	// (route_id, created_at) index. Soft-deleted rows are included on purpose.
	var ids []string
	err := db.Raw(`SELECT n.id FROM notifications n JOIN routes r ON r.id = n.route_id
		WHERE r.ephemeral AND n.created_at < ? ORDER BY n.created_at LIMIT ?`, olderThan, limit).Scan(&ids).Error
	if err != nil {
		return result, fmt.Errorf("select expired ephemeral notifications: %w", err)
	}
	if len(ids) == 0 {
		return result, nil
	}

	// Children before parents, in one transaction: a failure leaves both for the next run.
	err = db.Transaction(func(tx *gorm.DB) error {
		statuses := tx.Exec("DELETE FROM notification_statuses WHERE notification_id IN ?", ids)
		if statuses.Error != nil {
			return fmt.Errorf("delete statuses: %w", statuses.Error)
		}
		notifications := tx.Exec("DELETE FROM notifications WHERE id IN ?", ids)
		if notifications.Error != nil {
			return fmt.Errorf("delete notifications: %w", notifications.Error)
		}
		result = PurgeResult{Notifications: int(notifications.RowsAffected), Statuses: int(statuses.RowsAffected)}
		return nil
	})
	if err != nil {
		return PurgeResult{}, err
	}
	return result, nil
}

// finishRetentionIndexes builds the indexes the retention job relies on, outside the
// migration transaction and while the service keeps running (CREATE INDEX CONCURRENTLY).
// A valid index means done; an invalid one left by an interrupted build is rebuilt.
func finishRetentionIndexes(ctx context.Context, dbPool pool.Pool) error {
	db := dbPool.DB(SystemScope(ctx, "retention indexes"), false)
	if db == nil {
		return errors.New("datastore has no writable connection")
	}
	for _, index := range []struct{ name, on string }{
		{retentionNotificationIndex, "notifications (route_id, created_at)"},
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
			if err = db.Exec("DROP INDEX CONCURRENTLY IF EXISTS " + index.name).Error; err != nil {
				return fmt.Errorf("dropping invalid %s: %w", index.name, err)
			}
		}
		if err = db.Exec("CREATE INDEX CONCURRENTLY IF NOT EXISTS " + index.name + " ON " + index.on).Error; err != nil {
			return fmt.Errorf("creating %s: %w", index.name, err)
		}
	}
	return nil
}
