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

	if err := addRoutingMarkerColumns(ctx, dbPool); err != nil {
		return err
	}

	return dbManager.Migrate(ctx, dbPool, migrationPath,
		&models.Route{}, &models.Language{}, &models.Template{},
		&models.TemplateData{}, &models.Notification{}, &models.NotificationStatus{})
}

// addRoutingMarkerColumns adds the routing marker columns of an existing notifications
// table under a lock timeout, before AutoMigrate would add them with an ALTER that waits
// for its lock without bound and queues live readers and writers behind it. On a busy
// table the setup Job fails fast and retries. A fresh database has no table yet;
// AutoMigrate creates it with the columns.
func addRoutingMarkerColumns(ctx context.Context, dbPool pool.Pool) error {
	db := dbPool.DB(ctx, false)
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
			"ALTER TABLE notifications ADD COLUMN IF NOT EXISTS routing_attempts integer NOT NULL DEFAULT 0",
		} {
			if err := tx.Exec(stmt).Error; err != nil {
				return fmt.Errorf("adding routing marker columns: %w", err)
			}
		}
		return nil
	})
}
