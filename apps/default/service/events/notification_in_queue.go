package events

import (
	"context"
	"errors"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/pkg/constants"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/frame/v3/queue"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/proto"
)

// NotificationInQueueEvent is the event name for queuing incoming notifications
const NotificationInQueueEvent = "notification.in.queue"

type NotificationInQueue struct {
	qMan             queue.Manager
	eventMan         events.Manager
	profileCli       profilev1connect.ProfileServiceClient
	notificationRepo repository.NotificationRepository
	languageRepo     repository.LanguageRepository
	routeRepo        repository.RouteRepository
	statusRepo       repository.NotificationStatusRepository
}

// NewNotificationInQueue creates a new NotificationInQueue event handler
func NewNotificationInQueue(_ context.Context, qMan queue.Manager, eventMan events.Manager,
	notificationRepo repository.NotificationRepository, languageRepo repository.LanguageRepository,
	routeRepo repository.RouteRepository, profileCli profilev1connect.ProfileServiceClient,
	statusRepo repository.NotificationStatusRepository) *NotificationInQueue {

	return &NotificationInQueue{
		statusRepo:       statusRepo,
		qMan:             qMan,
		eventMan:         eventMan,
		profileCli:       profileCli,
		notificationRepo: notificationRepo,
		languageRepo:     languageRepo,
		routeRepo:        routeRepo,
	}
}

func (e *NotificationInQueue) Name() string {
	return NotificationInQueueEvent
}

func (e *NotificationInQueue) PayloadType() any {
	pType := ""
	return &pType
}

func (e *NotificationInQueue) Validate(ctx context.Context, payload any) error {
	if _, ok := payload.(*string); !ok {
		return errors.New(" payload is not of type string")
	}

	return nil
}

func (e *NotificationInQueue) Execute(ctx context.Context, payload any) error {
	notificationID := *payload.(*string)
	logger := util.Log(ctx).WithFields(map[string]any{"type": e.Name(), "notification_id": notificationID})
	defer logger.Release()
	logger.Debug("event handler started")

	n, err := e.notificationRepo.GetByID(ctx, notificationID)
	if err != nil {
		logger.WithError(err).Error("could not get notification from db")
		return err
	}

	// A redelivered or duplicated delivery step must not publish again once delivery
	// started (also for notifications routed by a pod without the routed marker).
	if started, startErr := deliveryStarted(ctx, e.statusRepo, n); startErr != nil {
		return startErr
	} else if started {
		logger.Debug("delivery already started, skipping duplicate")
		return nil
	}

	// Inbound consumers receive the same wire format integrations do for outbound:
	// the public proto encoding plus tenancy/route headers.
	var language *models.Language
	if n.LanguageID != "" {
		language, err = e.languageRepo.GetByID(ctx, n.LanguageID)
		if err != nil {
			logger.WithError(err).WithField("language_id", n.LanguageID).Warn("could not get language, publishing without it")
			language = nil
		}
	}

	binaryProto, err := proto.Marshal(n.ToAPI(nil, language, nil))
	if err != nil {
		logger.WithError(err).Error("could not marshal notification")
		nStatus := models.NotificationStatus{
			NotificationID: n.GetID(),
			State:          int32(commonv1.STATE_INACTIVE),
			Status:         int32(commonv1.STATUS_FAILED),
			Extra: data.JSONMap{
				"error": err.Error(),
				"step":  "marshal_notification",
			},
		}
		nStatus.GenID(ctx)
		return e.eventMan.Emit(ctx, NotificationStatusSaveEvent, &nStatus)
	}

	metadata := map[string]string{
		constants.TenantIDHeaderName:    n.TenantID,
		constants.PartitionIDHeaderName: n.PartitionID,
		constants.RouteIDHeaderName:     n.RouteID,
	}

	// Queue a message for further processing by peripheral services
	err = publishToRoute(ctx, e.qMan, e.routeRepo, n.GetID(), n.RouteID, binaryProto, metadata)
	if err != nil {
		return routeFailure(ctx, logger, e.eventMan, n, err)
	}

	nStatus := models.NotificationStatus{
		NotificationID: n.GetID(),
		State:          int32(commonv1.STATE_ACTIVE),
		Status:         int32(commonv1.STATUS_IN_PROCESS),
		Extra: data.JSONMap{
			"step": "queued_for_processing",
		},
	}

	nStatus.GenID(ctx)

	// The message is already published. Failing here would redeliver this step and
	// publish it again, so a lost status is logged, not retried (as in out.queue).
	if err = e.eventMan.Emit(ctx, NotificationStatusSaveEvent, &nStatus); err != nil {
		logger.WithError(err).Error("published, but could not emit the in-process status")
	}

	logger.Debug("event handler completed successfully")
	return nil
}

// deliveryStarted reports whether the notification's current status shows its delivery
// started (in process, or final).
func deliveryStarted(ctx context.Context, statusRepo repository.NotificationStatusRepository, n *models.Notification) (bool, error) {
	if statusRepo == nil || n.StatusID == "" {
		return false, nil
	}
	st, err := statusRepo.GetByID(ctx, n.StatusID)
	if err != nil {
		if data.ErrorIsNoRows(err) {
			return false, nil
		}
		return false, err
	}
	return st.DeliveryStarted(), nil
}
