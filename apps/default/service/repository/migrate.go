package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"gorm.io/gorm"
)

func Migrate(ctx context.Context, dbManager datastore.Manager, migrationPath string) error {
	dbPool := dbManager.GetPool(ctx, datastore.DefaultMigrationPoolName)
	if dbPool == nil {
		return errors.New("datastore pool is not initialised")
	}

	if err := addNotificationColumns(ctx, dbPool); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}

	if err := dbManager.Migrate(ctx, dbPool, migrationPath,
		&models.Route{}, &models.Language{}, &models.Template{},
		&models.TemplateData{}, &models.Notification{}, &models.NotificationStatus{},
		&models.EmailLayout{}, &models.ContactOptOut{}); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}

	if err := finishRoutingMarkers(ctx, dbPool); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if err := finishRetentionIndexes(ctx, dbPool); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	return nil
}

// addNotificationColumns adds the columns introduced after the notifications table
// (the routing markers, attachments_trusted) to an existing table under a lock timeout,
// before AutoMigrate would add them with an ALTER that waits for its lock without bound
// and queues live readers and writers behind it. On a busy table the setup Job fails
// fast and retries. A fresh database has no table yet; AutoMigrate creates it with the
// columns.
func addNotificationColumns(ctx context.Context, dbPool pool.Pool) error {
	// A system principal, as secure tenancy modes refuse a connection without claims.
	db := dbPool.DB(SystemScope(ctx, "notification columns"), false)
	if db == nil {
		return errors.New("datastore has no writable connection")
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var exists bool
		if err := tx.Raw("SELECT to_regclass('public.notifications') IS NOT NULL").Scan(&exists).Error; err != nil {
			return err
		}
		if !exists {
			return nil
		}
		for _, stmt := range []string{
			"SET LOCAL lock_timeout = '10s'",
			"ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routing_claimed_at timestamptz",
			"ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routed_at timestamptz",
			"ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routing_attempts bigint NOT NULL DEFAULT 0",
			"ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routing_claimed boolean NOT NULL DEFAULT false",
			"ALTER TABLE notifications ADD COLUMN IF NOT EXISTS attachments_trusted boolean NOT NULL DEFAULT false",
			"ALTER TABLE notifications ADD COLUMN IF NOT EXISTS opt_out_exempt boolean NOT NULL DEFAULT false",
			// now() is stable, not volatile, so on Postgres 11+ this is a catalog-only change:
			// existing rows read the default as of this statement, no rewrite.
			"ALTER TABLE notifications ADD COLUMN IF NOT EXISTS received_at timestamptz NOT NULL DEFAULT now()",
		} {
			if err := tx.Exec(stmt).Error; err != nil {
				return fmt.Errorf("adding notification columns: %w", err)
			}
		}
		return widenNotificationType(tx)
	})
}

// widenNotificationType widens notification_type (once varchar(10)) to the model's
// width, under the caller's lock timeout rather than in AutoMigrate. Widening a varchar
// changes only the catalog, not the rows, so the ACCESS EXCLUSIVE lock is held briefly.
func widenNotificationType(tx *gorm.DB) error {
	var width *int
	if err := tx.Raw(`SELECT character_maximum_length FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'notifications' AND column_name = 'notification_type'`).
		Scan(&width).Error; err != nil {
		return fmt.Errorf("reading notification_type width: %w", err)
	}
	if width == nil || *width >= models.MaxNotificationType {
		return nil
	}
	stmt := fmt.Sprintf("ALTER TABLE notifications ALTER COLUMN notification_type TYPE varchar(%d)", models.MaxNotificationType)
	if err := tx.Exec(stmt).Error; err != nil {
		return fmt.Errorf("widening notification_type: %w", err)
	}
	return nil
}

const (
	routingPendingIndex  = "idx_notifications_routing_pending"
	routingBackfillBatch = 1000
)

// finishRoutingMarkers backfills routed_at for notifications that got past routing
// before the markers existed, then builds the sweeper's index. Both run outside the
// migration transaction while the service keeps running: the backfill in short
// batches (each its own transaction, under a lock timeout, walking ids in order), the
// index with CREATE INDEX CONCURRENTLY. A valid index means both are done, so later
// runs return at once; after an interrupted run the backfill resumes (it only touches
// rows still unmarked) and an invalid index left by an interrupted build is rebuilt.
//
// A row counts as routed from its current status: delivery started or ended
// (IN_PROCESS, FAILED, SUCCESSFUL), or the routing step's "routed_for_queue" status.
// Not route_id or state: Release sets ACTIVE before routing runs, and inbound sends
// carry their route id from the client, so those rows still have a routing step to run.
func finishRoutingMarkers(ctx context.Context, dbPool pool.Pool) error {
	ctx = SystemScope(ctx, "routing marker backfill")
	db := dbPool.DB(ctx, false)
	if db == nil {
		return errors.New("datastore has no writable connection")
	}

	valid, exists, err := indexState(db, routingPendingIndex)
	if err != nil || valid {
		return err
	}

	if err = backfillRoutedAt(db); err != nil {
		return err
	}

	// CONCURRENTLY cannot run inside a transaction. Under the system principal's
	// match-all scope frame sends argument-less statements as they are, outside any
	// binding transaction.
	if exists {
		if err = db.Exec("DROP INDEX CONCURRENTLY IF EXISTS " + routingPendingIndex).Error; err != nil {
			return fmt.Errorf("dropping invalid %s: %w", routingPendingIndex, err)
		}
	}
	err = db.Exec("CREATE INDEX CONCURRENTLY IF NOT EXISTS " + routingPendingIndex +
		" ON notifications (released_at) WHERE released_at IS NOT NULL AND routed_at IS NULL AND deleted_at IS NULL").Error
	if err != nil {
		return fmt.Errorf("creating %s: %w", routingPendingIndex, err)
	}
	return nil
}

func indexState(db *gorm.DB, name string) (valid, exists bool, err error) {
	var states []bool
	err = db.Raw(`SELECT i.indisvalid FROM pg_class c JOIN pg_index i ON i.indexrelid = c.oid WHERE c.relname = ?`,
		name).Scan(&states).Error
	if err != nil {
		return false, false, fmt.Errorf("index state of %s: %w", name, err)
	}
	if len(states) == 0 {
		return false, false, nil
	}
	return states[0], true, nil
}

func backfillRoutedAt(db *gorm.DB) error {
	last := ""
	for {
		var ids []string
		if err := db.Raw(`SELECT id FROM notifications WHERE id > ? ORDER BY id LIMIT ?`,
			last, routingBackfillBatch).Scan(&ids).Error; err != nil {
			return fmt.Errorf("backfilling routed_at: listing ids after %q: %w", last, err)
		}
		if len(ids) == 0 {
			return nil
		}
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SET LOCAL lock_timeout = '5s'").Error; err != nil {
				return err
			}
			return tx.Exec(`UPDATE notifications n SET routed_at = n.modified_at
				FROM notification_statuses s
				WHERE n.id IN ? AND n.routed_at IS NULL AND s.id = n.status_id
				  AND (s.status IN ? OR s.extra ->> 'step' = ?)`,
				ids, deliveryStartedStatuses, StepRoutedForQueue).Error
		})
		if err != nil {
			return fmt.Errorf("backfilling routed_at after %q: %w", last, err)
		}
		last = ids[len(ids)-1]
	}
}
