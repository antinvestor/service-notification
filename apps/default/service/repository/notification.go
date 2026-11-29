package repository

import (
	"context"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/frame/v3/workerpool"
)

type NotificationRepository interface {
	datastore.BaseRepository[*models.Notification]
	GetByIDList(ctx context.Context, id ...string) ([]*models.Notification, error)
	GetByExternalID(ctx context.Context, externalID string) (*models.Notification, error)

	// ClaimRouting marks a released notification as being routed (state CHECKED). It
	// succeeds from CREATED, or from a CHECKED claim older than lease (its routing never
	// happened: the pod died, or the emit failed). Exactly one caller wins a claim.
	ClaimRouting(ctx context.Context, id string, lease time.Duration) (bool, error)
	// ReleaseAndClaim sets released_at and claims routing in one update. It reports false
	// when the notification was already released.
	ReleaseAndClaim(ctx context.Context, id string, at time.Time) (bool, error)
	// UnclaimRouting hands a claim back (CHECKED to CREATED) after the routing emit failed.
	UnclaimRouting(ctx context.Context, id string) error
	// MoveStatus writes the status columns only while the notification still points at
	// expectedStatusID. It never touches version, so other writers' version-checked
	// updates are not invalidated.
	MoveStatus(ctx context.Context, id, expectedStatusID string, columns map[string]any) (bool, error)
	// SetColumns writes columns unconditionally (no version check, no version bump).
	SetColumns(ctx context.Context, id string, columns map[string]any) (bool, error)
	// ListRoutingStuck returns released notifications not routed whose last change is
	// older than before, in every partition.
	ListRoutingStuck(ctx context.Context, before time.Time, limit int) ([]*models.Notification, error)
}

type notificationRepository struct {
	datastore.BaseRepository[*models.Notification]
}

func NewNotificationRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) NotificationRepository {
	return &notificationRepository{
		BaseRepository: datastore.NewBaseRepository[*models.Notification](
			ctx, dbPool, workMan, func() *models.Notification { return &models.Notification{} },
		),
	}
}

func (repo *notificationRepository) GetByPartitionAndID(ctx context.Context, partitionID string, id string) (*models.Notification, error) {
	notification := models.Notification{}
	err := repo.Pool().DB(ctx, true).First(&notification, "partition_id = ? AND id = ?", partitionID, id).Error
	if err != nil {
		return nil, err
	}
	return &notification, nil
}

func (repo *notificationRepository) GetByIDList(ctx context.Context, id ...string) ([]*models.Notification, error) {
	var notifications []*models.Notification
	err := repo.Pool().DB(ctx, true).Find(&notifications, "id IN ?", id).Error
	if err != nil {
		return nil, err
	}
	return notifications, nil
}

// GetByExternalID resolves a notification from the provider-assigned message id recorded
// when it was dispatched. Delivery reports only carry this id.
func (repo *notificationRepository) GetByExternalID(ctx context.Context, externalID string) (*models.Notification, error) {
	notification := models.Notification{}
	err := repo.Pool().DB(ctx, true).
		Order("created_at DESC").
		First(&notification, "external_id = ?", externalID).Error
	if err != nil {
		return nil, err
	}
	return &notification, nil
}

func (repo *notificationRepository) conditionalUpdate(ctx context.Context, columns map[string]any,
	where string, args ...any) (bool, error) {
	columns["modified_at"] = time.Now()
	result := repo.Pool().DB(ctx, false).Model(&models.Notification{}).
		Where(where, args...).UpdateColumns(columns)
	if result.Error != nil {
		return false, result.Error
	}
	return result.RowsAffected > 0, nil
}

func (repo *notificationRepository) ClaimRouting(ctx context.Context, id string, lease time.Duration) (bool, error) {
	return repo.conditionalUpdate(ctx, map[string]any{"state": int32(commonv1.STATE_CHECKED)},
		"id = ? AND released_at IS NOT NULL AND (state = ? OR (state = ? AND modified_at < ?))",
		id, int32(commonv1.STATE_CREATED), int32(commonv1.STATE_CHECKED), time.Now().Add(-lease))
}

func (repo *notificationRepository) ReleaseAndClaim(ctx context.Context, id string, at time.Time) (bool, error) {
	return repo.conditionalUpdate(ctx, map[string]any{"released_at": at, "state": int32(commonv1.STATE_CHECKED)},
		"id = ? AND released_at IS NULL", id)
}

func (repo *notificationRepository) UnclaimRouting(ctx context.Context, id string) error {
	_, err := repo.conditionalUpdate(ctx, map[string]any{"state": int32(commonv1.STATE_CREATED)},
		"id = ? AND state = ?", id, int32(commonv1.STATE_CHECKED))
	return err
}

func (repo *notificationRepository) MoveStatus(ctx context.Context, id, expectedStatusID string,
	columns map[string]any) (bool, error) {
	return repo.conditionalUpdate(ctx, columns, "id = ? AND COALESCE(status_id, '') = ?", id, expectedStatusID)
}

func (repo *notificationRepository) SetColumns(ctx context.Context, id string, columns map[string]any) (bool, error) {
	return repo.conditionalUpdate(ctx, columns, "id = ?", id)
}

func (repo *notificationRepository) ListRoutingStuck(ctx context.Context, before time.Time, limit int) ([]*models.Notification, error) {
	var stuck []*models.Notification
	err := repo.Pool().DB(tenancy.WithSkipEnforcement(ctx), true).
		Where("released_at IS NOT NULL AND state IN ? AND modified_at < ?",
			[]int32{int32(commonv1.STATE_CREATED), int32(commonv1.STATE_CHECKED)}, before).
		Order("modified_at ASC").Limit(limit).Find(&stuck).Error
	return stuck, err
}
