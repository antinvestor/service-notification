package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/workerpool"
)

type NotificationStatusRepository interface {
	datastore.BaseRepository[*models.NotificationStatus]
	GetByIDList(ctx context.Context, id ...string) ([]*models.NotificationStatus, error)
	GetByNotificationID(ctx context.Context, notificationId string) ([]models.NotificationStatus, error)
	// SetExtra replaces a status row's extra without a version check.
	SetExtra(ctx context.Context, id string, extra data.JSONMap) (bool, error)
}

type notificationStatusRepository struct {
	datastore.BaseRepository[*models.NotificationStatus]
}

func NewNotificationStatusRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) NotificationStatusRepository {
	return &notificationStatusRepository{
		BaseRepository: datastore.NewBaseRepository[*models.NotificationStatus](
			ctx, dbPool, workMan, func() *models.NotificationStatus { return &models.NotificationStatus{} },
		),
	}
}

func (repo *notificationStatusRepository) GetByIDList(ctx context.Context, id ...string) ([]*models.NotificationStatus, error) {
	var notificationStatuses []*models.NotificationStatus
	err := repo.Pool().DB(ctx, true).Find(&notificationStatuses, "id IN ?", id).Error
	if err != nil {
		return nil, err
	}
	return notificationStatuses, nil
}

func (repo *notificationStatusRepository) GetByNotificationID(ctx context.Context, notificationId string) ([]models.NotificationStatus, error) {
	var notificationStatusList []models.NotificationStatus

	err := repo.Pool().DB(ctx, true).Find(&notificationStatusList,
		"notification_id = ? ", notificationId).Error
	if err != nil {
		return nil, err
	}
	return notificationStatusList, nil
}

func (repo *notificationStatusRepository) SetExtra(ctx context.Context, id string, extra data.JSONMap) (bool, error) {
	result := repo.Pool().DB(ctx, false).Model(&models.NotificationStatus{}).
		Where("id = ?", id).UpdateColumns(map[string]any{"extra": extra, "modified_at": time.Now()})
	if result.Error != nil {
		return false, fmt.Errorf("set notification status extra: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}
