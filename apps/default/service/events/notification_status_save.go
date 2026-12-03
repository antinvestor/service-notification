package events

import (
	"context"
	"errors"
	"fmt"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/util"
	"gorm.io/gorm"
)

// NotificationStatusSaveEvent is the event name for saving notification status records
const NotificationStatusSaveEvent = "notificationStatus.save"

type NotificationStatusSave struct {
	eventMan               events.Manager
	NotificationRepo       repository.NotificationRepository
	notificationStatusRepo repository.NotificationStatusRepository
	// routeRepo, when set, lets a fallback be skipped when no route of its channel
	// exists (a deployment with no SMS provider); priorityPartition is where sign-in
	// codes are routed (as in NotificationOutRoute).
	routeRepo         repository.RouteRepository
	priorityPartition string
}

// StatusExtraDeliveryError is the status extra naming, in a word a caller can act on,
// why a send could not be delivered at all.
const StatusExtraDeliveryError = "delivery_error"

// DeliveryErrorUnreachable: the provider cannot reach the recipient on the channel
// (e.g. the number is not on WhatsApp) and no other channel can carry the message.
// The caller should ask for another contact (an email address, or a WhatsApp number).
const DeliveryErrorUnreachable = "recipient_unreachable"

// WithFallbackRoutes makes a failed send fall back only when a send route of the
// fallback channel exists for it; otherwise its failure is final and says so.
func (e *NotificationStatusSave) WithFallbackRoutes(routeRepo repository.RouteRepository, priorityPartition string) *NotificationStatusSave {
	e.routeRepo, e.priorityPartition = routeRepo, priorityPartition
	return e
}

// fallbackRouteExists reports whether a send route of channel could carry n's fallback:
// in n's partition or, for a sign-in code, the priority partition.
func (e *NotificationStatusSave) fallbackRouteExists(ctx context.Context, n *models.Notification, channel string) (bool, error) {
	if e.routeRepo == nil {
		return true, nil // not configured: behave as before and let routing decide
	}
	partitions := []string{n.PartitionID}
	if n.OptOutExempt && e.priorityPartition != "" && len(PriorityChannels([]string{channel})) > 0 {
		partitions = append(partitions, e.priorityPartition)
	}
	scope := repository.SystemScope(ctx, "fallback route check")
	for _, p := range partitions {
		routes, err := e.routeRepo.GetByModeTypeAndPartitionID(scope, models.RouteModeTransmit, channel, p)
		if err != nil {
			return false, err
		}
		if len(routes) > 0 {
			return true, nil
		}
	}
	return false, nil
}

// NewNotificationStatusSave creates a new NotificationStatusSave event handler
func NewNotificationStatusSave(_ context.Context, eventMan events.Manager, notificationRepo repository.NotificationRepository, notificationStatusRepo repository.NotificationStatusRepository) *NotificationStatusSave {

	return &NotificationStatusSave{
		eventMan:               eventMan,
		NotificationRepo:       notificationRepo,
		notificationStatusRepo: notificationStatusRepo,
	}
}

func (e *NotificationStatusSave) Name() string {
	return NotificationStatusSaveEvent
}

func (e *NotificationStatusSave) PayloadType() any {
	return &models.NotificationStatus{}
}

func (e *NotificationStatusSave) Validate(_ context.Context, payload any) error {
	notificationStatus, ok := payload.(*models.NotificationStatus)
	if !ok {
		return errors.New(" payload is not of type models.NotificationStatus")
	}

	if notificationStatus.GetID() == "" {
		return errors.New(" notificationStatus Id should already have been set ")
	}

	return nil
}

func (e *NotificationStatusSave) Execute(ctx context.Context, payload any) error {
	nStatus := payload.(*models.NotificationStatus)

	logger := util.Log(ctx).WithFields(map[string]any{"type": e.Name(), "notification_id": nStatus.NotificationID})
	defer logger.Release()
	logger.Debug("event handler started")

	isDuplicate := false
	err := e.notificationStatusRepo.Create(ctx, nStatus)
	if err != nil {
		if data.ErrorIsDuplicateKey(err) {
			isDuplicate = true
			logger.Debug("notification status already exists, skipping duplicate")
		} else {
			logger.WithError(err).Error("could not save notification status to db")
			return err
		}
	}

	n, err := e.applyStatus(ctx, logger, nStatus)
	if err != nil {
		return err
	}

	if !isDuplicate {
		recordStatusMetrics(ctx, n, nStatus)
	}

	// Only a failure that became the notification's status falls back; one that arrived
	// after a delivery (see NotificationStatus.Supersedes) changes nothing. This runs on
	// redelivery too: if the first attempt persisted the status but failed to emit the
	// fallback, the retry still schedules it. The child's deterministic id and the save
	// handler's routing claim keep the fallback to one send.
	if n.StatusID != nStatus.ID {
		logger.Debug("event handler completed successfully")
		return nil
	}
	if err = e.scheduleFallback(ctx, logger, n, nStatus); err != nil {
		return err
	}

	logger.Debug("event handler completed successfully")
	return nil
}

// maxStatusApplyAttempts bounds the retries when concurrent status events race to update
// the same notification; past it the event is redelivered.
const maxStatusApplyAttempts = 10

// applyStatus moves the notification to nStatus unless the notification already holds a
// status further along (see NotificationStatus.Supersedes). The update is conditional on
// the notification's version, so a concurrent status event is re-evaluated, not
// overwritten. A status that does not apply is still kept as history, and still records
// a provider id the notification lacks, because delivery reports are matched by it.
func (e *NotificationStatusSave) applyStatus(ctx context.Context, logger *util.LogEntry, nStatus *models.NotificationStatus) (*models.Notification, error) {
	for range maxStatusApplyAttempts {
		n, err := e.NotificationRepo.GetByID(ctx, nStatus.NotificationID)
		if err != nil {
			logger.WithError(err).Error("could not get notification from db")
			return nil, err
		}

		current, err := e.currentStatus(ctx, n)
		if err != nil {
			logger.WithError(err).Error("could not get current notification status")
			return nil, err
		}

		expected := n.StatusID
		columns := map[string]any{}
		applies := nStatus.Supersedes(current)
		moves := applies && n.StatusID != nStatus.ID
		if moves {
			n.StatusID = nStatus.ID
			n.State = nStatus.State
			columns["status_id"], columns["state"] = n.StatusID, n.State
			if nStatus.IsFinal() {
				// A final status ends routing for good, whatever state a client reported.
				columns["routed_at"] = gorm.Expr("COALESCE(routed_at, ?)", time.Now())
			}
		} else if !applies {
			logger.WithFields(map[string]any{
				"current_status_id": n.StatusID,
				"status_id":         nStatus.ID,
			}).Debug("status is behind the notification's current status, keeping it as history only")
		}
		if n.TransientID == "" && nStatus.TransientID != "" {
			n.TransientID = nStatus.TransientID
			columns["transient_id"] = n.TransientID
		}
		if nStatus.ExternalID != "" && nStatus.ExternalID != n.ExternalID && (applies || n.ExternalID == "") {
			n.ExternalID = nStatus.ExternalID
			columns["external_id"] = n.ExternalID
		}
		if len(columns) == 0 {
			return n, nil
		}

		// Conditional on the status the decision was made against, and without touching
		// version, so concurrent status events re-evaluate and other writers' updates of
		// the row (route, release) are not invalidated.
		var updated bool
		if moves {
			updated, err = e.NotificationRepo.MoveStatus(ctx, n.GetID(), expected, columns)
		} else {
			updated, err = e.NotificationRepo.SetColumns(ctx, n.GetID(), columns)
		}
		if err != nil {
			logger.WithError(err).Error("could not save notification update to db")
			return nil, err
		}
		if updated {
			return n, nil
		}
		logger.Debug("notification changed concurrently, re-evaluating status")
	}
	return nil, fmt.Errorf("notification %s kept changing while applying status %s", nStatus.NotificationID, nStatus.ID)
}

func (e *NotificationStatusSave) currentStatus(ctx context.Context, n *models.Notification) (*models.NotificationStatus, error) {
	if n.StatusID == "" {
		return nil, nil
	}
	current, err := e.notificationStatusRepo.GetByID(ctx, n.StatusID)
	if err != nil {
		if data.ErrorIsNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return current, nil
}

// scheduleFallback retries a failed outbound notification once on the channel the
// integration nominated in the status extra (for example WhatsApp -> SMS when the
// recipient has no WhatsApp account). Children never fall back again.
func (e *NotificationStatusSave) scheduleFallback(ctx context.Context, logger *util.LogEntry, n *models.Notification, nStatus *models.NotificationStatus) error {
	if commonv1.STATUS(nStatus.Status) != commonv1.STATUS_FAILED || !n.OutBound || n.ParentID != "" {
		return nil
	}

	channel := nStatus.Extra.GetString(models.StatusExtraFallbackChannel)
	if channel == "" || channel == n.NotificationType {
		return nil
	}

	if exists, err := e.fallbackRouteExists(ctx, n, channel); err != nil {
		logger.WithError(err).Error("could not look up fallback routes")
		return err
	} else if !exists {
		// Nothing else can carry it (no SMS provider): the failure is final and names why,
		// so the sender (e.g. the sign-in flow) can ask for another contact instead of
		// waiting for a retry that will never come.
		nStatus.Extra[StatusExtraDeliveryError] = DeliveryErrorUnreachable
		nStatus.Extra["fallback_unavailable"] = channel
		if _, err := e.notificationStatusRepo.SetExtra(ctx, nStatus.GetID(), nStatus.Extra); err != nil {
			logger.WithError(err).Warn("could not record the final delivery error on the status")
		}
		logger.WithFields(map[string]any{"channel": n.NotificationType, "fallback_channel": channel,
			"contact_id": n.RecipientContactID}).
			Warn("recipient unreachable: the provider cannot deliver on this channel and no route of the fallback channel exists")
		return nil
	}

	child := models.NewFallbackNotification(ctx, n, channel)

	logger = logger.WithFields(map[string]any{
		"fallback_channel":         channel,
		"fallback_notification_id": child.GetID(),
	})

	err := e.eventMan.Emit(ctx, NotificationSaveEvent, child)
	if err != nil {
		logger.WithError(err).Error("could not emit fallback notification save")
		return err
	}

	nStatus.Extra[models.StatusExtraFallbackNotificationID] = child.GetID()
	// Not version-checked: a redelivered status payload carries version 0.
	recorded, err := e.notificationStatusRepo.SetExtra(ctx, nStatus.GetID(), nStatus.Extra)
	switch {
	case err != nil:
		logger.WithError(err).Warn("could not record fallback notification id on parent status")
	case !recorded:
		logger.Warn("parent status row not found while recording its fallback notification id")
	}

	logger.Info("scheduled delivery retry on fallback channel")
	return nil
}
