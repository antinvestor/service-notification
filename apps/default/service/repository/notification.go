package repository

import (
	"context"
	"fmt"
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
	// FirstReplyID is the lowest id among the outbound notifications of partitionID
	// whose parent is parentID, or "" when there is none. Ids are xids, so this is
	// normally the earliest reply; replies stored at the same moment are ordered by id,
	// and two routed concurrently may both see themselves as first.
	FirstReplyID(ctx context.Context, parentID, partitionID string) (string, error)

	// ClaimRouting claims a released, not yet routed notification for routing. It
	// succeeds when routing was never claimed, or the last claim is older than
	// staleAfter (its routing step never ran: the pod died, or the emit failed). Exactly
	// one caller wins; every claim counts as an attempt.
	ClaimRouting(ctx context.Context, id string, staleAfter time.Duration) (bool, error)
	// ReleaseAndClaim sets released_at and claims routing in one update. It reports false
	// when the notification was already released.
	ReleaseAndClaim(ctx context.Context, id string, at time.Time) (bool, error)
	// UnclaimRouting hands a claim back after the routing emit failed; the attempt does
	// not count.
	UnclaimRouting(ctx context.Context, id string) error
	// MarkRouted sets routed_at, together with columns, only if no routing step or final
	// status got there first. The winner proceeds; a duplicate routing step stops. The
	// returned marker identifies this mark for UnmarkRouted.
	MarkRouted(ctx context.Context, id string, columns map[string]any) (time.Time, bool, error)
	// UnmarkRouted undoes a MarkRouted whose next step could not be emitted, if the mark
	// is still the one it set.
	UnmarkRouted(ctx context.Context, id string, marker time.Time) error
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
	// ListRoutingExpired returns notifications this version claimed for routing that are
	// still unrouted after maxAge and whose current claim (if any) is older than
	// staleAfter, in every partition.
	ListRoutingExpired(ctx context.Context, staleAfter, maxAge time.Duration, limit int) ([]*models.Notification, error)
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
		return false, fmt.Errorf("update notification (%s): %w", where, result.Error)
	}
	return result.RowsAffected > 0, nil
}

// MaxRoutingAttempts is how many claims (routing steps emitted) a notification gets. Once
// used up, claims fail and the sweeper fails the notification (step "routing").
const MaxRoutingAttempts = 3

func (repo *notificationRepository) ClaimRouting(ctx context.Context, id string, staleAfter time.Duration) (bool, error) {
	return repo.conditionalUpdate(ctx, claimColumns(time.Now()),
		"id = ? AND released_at IS NOT NULL AND routed_at IS NULL AND routing_attempts < ? AND "+
			"(routing_claimed_at IS NULL OR routing_claimed_at < ?)",
		id, MaxRoutingAttempts, time.Now().Add(-staleAfter))
}

func claimColumns(at time.Time) map[string]any {
	return map[string]any{
		"routing_claimed_at": at,
		"routing_claimed":    true,
		"routing_attempts":   gorm.Expr("routing_attempts + 1"),
	}
}

func (repo *notificationRepository) ReleaseAndClaim(ctx context.Context, id string, at time.Time) (bool, error) {
	columns := claimColumns(at)
	columns["released_at"] = at
	return repo.conditionalUpdate(ctx, columns, "id = ? AND released_at IS NULL", id)
}

func (repo *notificationRepository) UnclaimRouting(ctx context.Context, id string) error {
	_, err := repo.conditionalUpdate(ctx, map[string]any{
		"routing_claimed_at": nil,
		"routing_attempts":   gorm.Expr("GREATEST(routing_attempts - 1, 0)"),
	}, "id = ? AND routed_at IS NULL AND routing_claimed_at IS NOT NULL", id)
	return err
}

func (repo *notificationRepository) MarkRouted(ctx context.Context, id string, columns map[string]any) (time.Time, bool, error) {
	if columns == nil {
		columns = map[string]any{}
	}
	// Microseconds, the column's precision, so UnmarkRouted can match the stored value.
	marker := time.Now().UTC().Truncate(time.Microsecond)
	columns["routed_at"] = marker
	ok, err := repo.conditionalUpdate(ctx, columns, "id = ? AND routed_at IS NULL", id)
	return marker, ok, err
}

func (repo *notificationRepository) UnmarkRouted(ctx context.Context, id string, marker time.Time) error {
	_, err := repo.conditionalUpdate(ctx, map[string]any{"routed_at": nil}, "id = ? AND routed_at = ?", id, marker)
	return err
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
	err := RoutingStuckQuery(repo.Pool().DB(SystemScope(ctx, "routing sweep"), true), time.Now(), staleAfter, maxAge, limit).
		Find(&stuck).Error
	if err != nil {
		return nil, fmt.Errorf("list notifications with lapsed routing: %w", err)
	}
	return stuck, nil
}

// SystemPrincipalService is the service name of this service's system principal. It is
// allow-listed for match-all access (frame.WithSystemPrincipalAllowGlobal) so the
// sweeper, template recognition and the backfill keep working in secure tenancy modes.
const SystemPrincipalService = "service-notification"

// SystemScope elevates ctx to read and write every partition, for process-local work
// that is not on behalf of a caller (the routing sweeper, recognising templates by
// name, migrations). It uses frame's system principal rather than a bare Skip, which
// secure tenancy modes reject.
func SystemScope(ctx context.Context, reason string) context.Context {
	return tenancy.WithSystemPrincipal(ctx, tenancy.SystemPrincipal{
		ServiceName: SystemPrincipalService,
		Reason:      reason,
		AllowGlobal: true,
	})
}

func (repo *notificationRepository) ListRoutingExpired(ctx context.Context, staleAfter, maxAge time.Duration,
	limit int) ([]*models.Notification, error) {
	var expired []*models.Notification
	now := time.Now()
	// routing_claimed, not routing_attempts: a failed emit gives its attempt back, so a
	// row that only ever failed to emit (a long queue outage) still has 0 attempts.
	err := repo.Pool().DB(SystemScope(ctx, "routing sweep"), true).Model(&models.Notification{}).
		Where("released_at IS NOT NULL AND routed_at IS NULL AND released_at <= ? AND routing_claimed",
			now.Add(-maxAge)).
		Where("(routing_claimed_at IS NULL OR routing_claimed_at < ?)", now.Add(-staleAfter)).
		Where(deliveryNotStartedClause, deliveryStartedStatuses, StepRoutedForQueue).
		Order("released_at ASC").Limit(limit).Find(&expired).Error
	if err != nil {
		return nil, fmt.Errorf("list notifications past the routing window: %w", err)
	}
	return expired, nil
}

// deliveryNotStartedClause excludes notifications routed by a pod without the markers
// (rolling deploy): their status shows delivery started.
const deliveryNotStartedClause = "NOT EXISTS (SELECT 1 FROM notification_statuses s WHERE s.id = notifications.status_id AND " +
	"(s.status IN ? OR s.extra->>'step' = ?))"

// StepRoutedForQueue is the status step a routing step records once it routed.
const StepRoutedForQueue = "routed_for_queue"

// deliveryStartedStatuses are IN_PROCESS, FAILED and SUCCESSFUL.
var deliveryStartedStatuses = []int32{2, 3, 4} //nolint:gochecknoglobals // query constant

// RoutingStuckQuery selects released, unrouted notifications released between maxAge and
// staleAfter ago whose routing was never claimed or was claimed more than staleAfter ago.
// The idx_notifications_routing_pending partial index serves it.
func RoutingStuckQuery(db *gorm.DB, now time.Time, staleAfter, maxAge time.Duration, limit int) *gorm.DB {
	stale := now.Add(-staleAfter)
	return db.Model(&models.Notification{}).
		Where("released_at IS NOT NULL AND routed_at IS NULL AND released_at > ? AND released_at < ?",
			now.Add(-maxAge), stale).
		Where("(routing_claimed_at IS NULL OR routing_claimed_at < ?)", stale).
		Where(deliveryNotStartedClause, deliveryStartedStatuses, StepRoutedForQueue).
		Order("released_at ASC").Limit(limit)
}

func (repo *notificationRepository) FirstReplyID(ctx context.Context, parentID, partitionID string) (string, error) {
	var ids []string
	err := repo.Pool().DB(SystemScope(ctx, "first reply to an inbound message"), false).Model(&models.Notification{}).
		Where("parent_id = ? AND partition_id = ? AND out_bound", parentID, partitionID).
		Order("id ASC").Limit(1).Pluck("id", &ids).Error
	if err != nil {
		return "", fmt.Errorf("first reply to %s: %w", parentID, err)
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}
