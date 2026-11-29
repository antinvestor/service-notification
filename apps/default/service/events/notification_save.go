package events

import (
	"context"
	"errors"
	"fmt"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/util"
)

// NotificationSaveEvent is the event name for saving notification records
const NotificationSaveEvent = "notification.save"

type NotificationSave struct {
	eventMan               events.Manager
	notificationRepo       repository.NotificationRepository
	notificationStatusRepo repository.NotificationStatusRepository
}

// NewNotificationSave creates a new NotificationSave event handler
func NewNotificationSave(_ context.Context, eventMan events.Manager, notificationRepo repository.NotificationRepository,
	notificationStatusRepo repository.NotificationStatusRepository) *NotificationSave {
	return &NotificationSave{
		eventMan:               eventMan,
		notificationRepo:       notificationRepo,
		notificationStatusRepo: notificationStatusRepo,
	}
}

func (e *NotificationSave) Name() string {
	return NotificationSaveEvent
}

func (e *NotificationSave) PayloadType() any {
	return &models.Notification{}
}

func (e *NotificationSave) Validate(ctx context.Context, payload any) error {
	notification, ok := payload.(*models.Notification)
	if !ok {
		return errors.New(" payload is not of type models.Notification")
	}

	if notification.GetID() == "" {
		return errors.New(" notification Id should already have been set ")
	}

	return nil
}

func (e *NotificationSave) Execute(ctx context.Context, payload any) error {
	notification := payload.(*models.Notification)

	logger := util.Log(ctx).WithFields(map[string]any{"type": e.Name(), "notification_id": notification.GetID()})
	defer logger.Release()
	logger.Debug("event handler started")

	// The initial status is written before the notification so that routing, which starts
	// once the notification exists, always finds a status to build on.
	initial := models.NewInitialStatus(notification)
	err := e.notificationStatusRepo.Create(ctx, initial)
	switch {
	case err == nil:
		recordStatusMetrics(ctx, notification, initial)
	case !data.ErrorIsDuplicateKey(err):
		logger.WithError(err).Error("could not save initial status to db")
		return err
	}

	if notification.StatusID == "" {
		notification.StatusID = initial.GetID()
		notification.State = initial.State
	}

	err = e.notificationRepo.Create(ctx, notification)
	if err != nil {
		if !data.ErrorIsDuplicateKey(err) {
			logger.WithError(err).Error("could not save to db")
			return err
		}

		// Redelivery. The first attempt may have saved the notification and then failed to
		// emit the next step; resume unless the notification has already moved on.
		stored, getErr := e.notificationRepo.GetByID(ctx, notification.GetID())
		if getErr != nil {
			logger.WithError(getErr).Error("could not load existing notification")
			return getErr
		}
		notification = stored
	}

	// Unreleased sends only record that they wait for release; that is idempotent.
	if notification.OutBound && !notification.IsReleased() {
		return e.markPendingRelease(ctx, logger, notification)
	}

	// Route once: whichever delivery of this save moves the notification out of CREATED
	// emits the routing step; a redelivery or a concurrent delivery finds it claimed.
	claimed, err := e.claimRouting(ctx, notification)
	if err != nil {
		logger.WithError(err).Error("could not claim notification for routing")
		return err
	}
	if !claimed {
		logger.Debug("notification already claimed for routing, skipping duplicate")
		return nil
	}

	next := NotificationOutRouteEvent
	if !notification.OutBound {
		next = NotificationInRouteEvent
	}
	if err = e.eventMan.Emit(ctx, next, notification.GetID()); err != nil {
		logger.WithError(err).Error("could not emit routing step")
		// Hand the claim back so the redelivered save can route it.
		if releaseErr := e.releaseRoutingClaim(ctx, notification); releaseErr != nil {
			logger.WithError(releaseErr).Warn("could not release routing claim; Release recovers it")
		}
		return err
	}

	logger.Debug("event handler completed successfully")
	return nil
}

// maxRoutingClaimAttempts bounds retries when other updates race the claim.
const maxRoutingClaimAttempts = 5

// claimRouting moves the notification from CREATED to CHECKED with a version-conditional
// update. It reports false when the notification already left CREATED, so exactly one
// delivery of a save routes it.
func (e *NotificationSave) claimRouting(ctx context.Context, n *models.Notification) (bool, error) {
	for range maxRoutingClaimAttempts {
		if commonv1.STATE(n.State) != commonv1.STATE_CREATED {
			return false, nil
		}
		n.State = int32(commonv1.STATE_CHECKED)
		updated, err := e.notificationRepo.Update(ctx, n, "state", "version", "modified_at")
		if err != nil {
			return false, err
		}
		if updated > 0 {
			return true, nil
		}
		// Another update won; look again.
		if n, err = e.notificationRepo.GetByID(ctx, n.GetID()); err != nil {
			return false, err
		}
	}
	return false, fmt.Errorf("notification %s kept changing while claiming it for routing", n.GetID())
}

// releaseRoutingClaim returns a claimed notification to CREATED after the routing emit
// failed, unless something else has moved it on meanwhile.
func (e *NotificationSave) releaseRoutingClaim(ctx context.Context, n *models.Notification) error {
	if commonv1.STATE(n.State) != commonv1.STATE_CHECKED {
		return nil
	}
	n.State = int32(commonv1.STATE_CREATED)
	_, err := e.notificationRepo.Update(ctx, n, "state", "version", "modified_at")
	return err
}

// markPendingRelease records that an unreleased send waits for Release. A redelivery
// after the status moved on records nothing.
func (e *NotificationSave) markPendingRelease(ctx context.Context, logger *util.LogEntry, notification *models.Notification) error {
	if commonv1.STATE(notification.State) != commonv1.STATE_CREATED {
		return nil
	}

	nStatus := models.NotificationStatus{
		NotificationID: notification.GetID(),
		State:          int32(commonv1.STATE_CHECKED.Number()),
		Status:         int32(commonv1.STATUS_QUEUED.Number()),
		Extra: data.JSONMap{
			"step": "pending_release",
		},
	}
	nStatus.GenID(ctx)

	if err := e.eventMan.Emit(ctx, NotificationStatusSaveEvent, &nStatus); err != nil {
		logger.WithError(err).Error("could not emit status")
		return err
	}
	return nil
}
