package events

import (
	"context"
	"errors"
	"time"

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
	routingLease           time.Duration
}

// DefaultRoutingClaimTimeout is how long a routing claim stands before a redelivered save
// or the sweeper may claim the notification again. A claim only ends when a routing step
// marks the notification routed, and that step may wait behind a long queue backlog, so
// the timeout is far above the worst queue lag expected; a duplicate routing step that
// still slips through stops at the routed marker.
const DefaultRoutingClaimTimeout = 15 * time.Minute

// SaveOption configures the save handler.
type SaveOption func(*NotificationSave)

// WithRoutingLease overrides DefaultRoutingClaimTimeout for this handler.
func WithRoutingLease(lease time.Duration) SaveOption {
	return func(e *NotificationSave) { e.routingLease = lease }
}

// NewNotificationSave creates a new NotificationSave event handler
func NewNotificationSave(_ context.Context, eventMan events.Manager, notificationRepo repository.NotificationRepository,
	notificationStatusRepo repository.NotificationStatusRepository, opts ...SaveOption) *NotificationSave {
	e := &NotificationSave{
		eventMan:               eventMan,
		notificationRepo:       notificationRepo,
		notificationStatusRepo: notificationStatusRepo,
		routingLease:           DefaultRoutingClaimTimeout,
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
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

	// Route once: whichever delivery of this save claims the notification (through
	// a conditional update on the routing markers) emits the routing step; a redelivery
	// or a concurrent delivery finds it claimed. A claim whose emit never happened (the
	// pod died) can be claimed again after the claim timeout, by a later redelivery or
	// by the sweeper.
	claimed, err := e.notificationRepo.ClaimRouting(ctx, notification.GetID(), e.routingLease)
	if err != nil {
		logger.WithError(err).Error("could not claim notification for routing")
		return err
	}
	if !claimed {
		logger.Debug("notification already claimed for routing, skipping duplicate")
		return nil
	}

	if err = emitRouting(ctx, e.eventMan, notification); err != nil {
		logger.WithError(err).Error("could not emit routing step")
		// Hand the claim back so the redelivered save can route it; if that fails too,
		// the claim lapses after the lease.
		if releaseErr := e.notificationRepo.UnclaimRouting(ctx, notification.GetID()); releaseErr != nil {
			logger.WithError(releaseErr).Warn("could not release routing claim; it lapses after the lease")
		}
		return err
	}

	logger.Debug("event handler completed successfully")
	return nil
}

// emitRouting emits the routing step of a claimed notification.
func emitRouting(ctx context.Context, eventMan events.Manager, n *models.Notification) error {
	next := NotificationOutRouteEvent
	if !n.OutBound {
		next = NotificationInRouteEvent
	}
	return eventMan.Emit(ctx, next, n.GetID())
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
