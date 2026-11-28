package events

import (
	"context"
	"errors"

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
		if commonv1.STATE(stored.State) != commonv1.STATE_CREATED {
			logger.Debug("notification already exists and has progressed, skipping duplicate")
			return nil
		}
		logger.Debug("notification already exists but has not progressed, resuming")
		notification = stored
	}

	if !notification.OutBound {
		err = e.eventMan.Emit(ctx, NotificationInRouteEvent, notification.GetID())
		if err != nil {
			logger.WithError(err).Error("could not emit for in route")
			return err
		}

		logger.Debug("event handler completed successfully")
		return nil
	}

	if notification.IsReleased() {
		err = e.eventMan.Emit(ctx, NotificationOutRouteEvent, notification.GetID())
		if err != nil {
			logger.WithError(err).Error("could not emit for queue out")
			return err
		}
	} else {
		nStatus := models.NotificationStatus{
			NotificationID: notification.GetID(),
			State:          int32(commonv1.STATE_CHECKED.Number()),
			Status:         int32(commonv1.STATUS_QUEUED.Number()),
			Extra: data.JSONMap{
				"step": "pending_release",
			},
		}

		nStatus.GenID(ctx)

		// Queue out notification status for further processing
		err = e.eventMan.Emit(ctx, NotificationStatusSaveEvent, &nStatus)
		if err != nil {
			logger.WithError(err).Error("could not emit status")
			return err
		}
	}

	logger.Debug("event handler completed successfully")
	return nil
}
