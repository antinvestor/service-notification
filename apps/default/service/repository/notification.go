package repository

import (
	"context"
	"time"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/frame/v3/workerpool"
	"gorm.io/gorm"
)

type NotificationRepository interface {
	datastore.BaseRepository[*models.Notification]
	GetByIDList(ctx context.Context, id ...string) ([]*models.Notification, error)
	GetByExternalID(ctx context.Context, externalID string) (*models.Notification, error)

	// ClaimRouting claims a released, not yet routed notification for routing. It
	// succeeds when routing was never claimed, or the last claim is older than
	// staleAfter (its routing step never ran: the pod died, or the emit failed). Exactly
	// one caller wins; every claim counts as an attempt.
	ClaimRouting(ctx context.Context, id string, staleAfter time.Duration) (bool, error)
	// ReleaseAndClaim sets released_at and claims routing in one update. It reports false
	// when the notification was already released.
	ReleaseAndClaim(ctx context.Context, id string, at time.Time) (bool, error)
	// UnclaimRouting hands a claim back after the routing emit failed.
	UnclaimRouting(ctx context.Context, id string) error
	// MarkRouted sets routed_at, together with columns, only if no routing step or final
	// status got there first. The winner proceeds; a duplicate routing step stops.
	MarkRouted(ctx context.Context, id string, columns map[string]any) (bool, error)
	// MoveStatus writes the status columns only while the notification still points at
	// expectedStatusID. It never touches version, so other writers' version-checked
	// updates are not invalidated.
	MoveStatus(ctx context.Context, id, expectedStatusID string, columns map[string]any) (bool, error)
	// SetColumns writes columns unconditionally (no version check, no version bump).
	SetColumns(ctx context.Context, id string, columns map[string]any) (bool, error)
	// ListRoutingStuck returns released, unrouted notifications whose routing was never
	// claimed or was claimed longer than staleAfter ago, released within maxAge, in every
	// partition.
	ListRoutingStuck(ctx context.Context, staleAfter, maxAge time.Duration, limit int) ([]*models.Notification, error)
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

func (repo *notificationRepository) ClaimRouting(ctx context.Context, id string, staleAfter time.Duration) (bool, error) {
	return repo.conditionalUpdate(ctx, claimColumns(time.Now()),
		"id = ? AND released_at IS NOT NULL AND routed_at IS NULL AND (routing_claimed_at IS NULL OR routing_claimed_at < ?)",
		id, time.Now().Add(-staleAfter))
}

func claimColumns(at time.Time) map[string]any {
	return map[string]any{
		"routing_claimed_at": at,
		"routing_attempts":   gorm.Expr("routing_attempts + 1"),
	}
}

func (repo *notificationRepository) ReleaseAndClaim(ctx context.Context, id string, at time.Time) (bool, error) {
	columns := claimColumns(at)
	columns["released_at"] = at
	return repo.conditionalUpdate(ctx, columns, "id = ? AND released_at IS NULL", id)
}

func (repo *notificationRepository) UnclaimRouting(ctx context.Context, id string) error {
	_, err := repo.conditionalUpdate(ctx, map[string]any{"routing_claimed_at": nil},
		"id = ? AND routed_at IS NULL", id)
	return err
}

func (repo *notificationRepository) MarkRouted(ctx context.Context, id string, columns map[string]any) (bool, error) {
	if columns == nil {
		columns = map[string]any{}
	}
	columns["routed_at"] = time.Now()
	return repo.conditionalUpdate(ctx, columns, "id = ? AND routed_at IS NULL", id)
}

func (repo *notificationRepository) MoveStatus(ctx context.Context, id, expectedStatusID string,
	columns map[string]any) (bool, error) {
	return repo.conditionalUpdate(ctx, columns, "id = ? AND COALESCE(status_id, '') = ?", id, expectedStatusID)
}

func (repo *notificationRepository) SetColumns(ctx context.Context, id string, columns map[string]any) (bool, error) {
	return repo.conditionalUpdate(ctx, columns, "id = ?", id)
}

func (repo *notificationRepository) ListRoutingStuck(ctx context.Context, staleAfter, maxAge time.Duration,
	limit int) ([]*models.Notification, error) {
	var stuck []*models.Notification
	err := RoutingStuckQuery(repo.Pool().DB(tenancy.WithSkipEnforcement(ctx), true), time.Now(), staleAfter, maxAge, limit).
		Find(&stuck).Error
	return stuck, err
}

// RoutingStuckQuery selects released, unrouted notifications released between maxAge and
// staleAfter ago whose routing was never claimed or was claimed more than staleAfter ago.
// The idx_notifications_routing_pending partial index serves it.
func RoutingStuckQuery(db *gorm.DB, now time.Time, staleAfter, maxAge time.Duration, limit int) *gorm.DB {
	stale := now.Add(-staleAfter)
	return db.Model(&models.Notification{}).
		Where("released_at IS NOT NULL AND routed_at IS NULL AND released_at > ? AND released_at < ?",
			now.Add(-maxAge), stale).
		Where("(routing_claimed_at IS NULL OR routing_claimed_at < ?)", stale).
		Order("released_at ASC").Limit(limit)
}
