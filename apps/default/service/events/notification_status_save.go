package events

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/pitabwire/frame/v3"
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
	// profileCli and optOutRepo, when set, let a failed WhatsApp send fall back to the
	// recipient's email address before the channel the integration nominated.
	profileCli profilev1connect.ProfileServiceClient
	optOutRepo repository.OptOutRepository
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

// WithFallbackContacts makes a WhatsApp send that cannot be delivered fall back to the
// recipient's email address when their profile has one (and it did not opt out of
// email), and only otherwise to the channel the integration nominated (SMS). Sign-in
// codes keep the nominated channel: the person asked for the code on their phone.
func (e *NotificationStatusSave) WithFallbackContacts(profileCli profilev1connect.ProfileServiceClient,
	optOutRepo repository.OptOutRepository) *NotificationStatusSave {
	e.profileCli, e.optOutRepo = profileCli, optOutRepo
	return e
}

// StatusExtraFallbackFailed is set on a parent's status when its fallback was sent and
// failed too: every channel failed and the message did not reach the recipient.
const StatusExtraFallbackFailed = "fallback_failed"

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

// fallbackTarget is one channel a failed send can be retried on, and the contact to
// address on it (empty: the parent's contact).
type fallbackTarget struct {
	channel   string
	contactID string
}

// fallbackTargets lists, in order of preference, the channels n's failure may be retried
// on: for a WhatsApp send that is not a sign-in code, the recipient's email address
// first, then the channel the integration nominated.
func (e *NotificationStatusSave) fallbackTargets(ctx context.Context, logger *util.LogEntry,
	n *models.Notification, nominated string) ([]fallbackTarget, error) {
	var targets []fallbackTarget
	if n.NotificationType == models.RouteTypeWhatsAppForm && !n.OptOutExempt && e.profileCli != nil {
		contactID, err := e.emailContact(ctx, logger, n)
		if err != nil {
			return nil, err
		}
		if contactID != "" {
			targets = append(targets, fallbackTarget{channel: models.RouteTypeEmailForm, contactID: contactID})
		}
	}
	if nominated != "" && nominated != n.NotificationType &&
		!slices.ContainsFunc(targets, func(t fallbackTarget) bool { return t.channel == nominated }) {
		targets = append(targets, fallbackTarget{channel: nominated})
	}
	return targets, nil
}

// emailContact returns the id of the recipient's first reachable email contact that did
// not opt out of email, or empty when the recipient has none (or no profile).
func (e *NotificationStatusSave) emailContact(ctx context.Context, logger *util.LogEntry, n *models.Notification) (string, error) {
	var profile *profilev1.ProfileObject
	if n.RecipientProfileID != "" {
		resp, err := e.profileCli.GetById(ctx, &profilev1.GetByIdRequest{Id: n.RecipientProfileID})
		switch {
		case err == nil:
			profile = resp.GetData()
		case !frame.ErrorIsNotFound(err):
			return "", fmt.Errorf("look up recipient profile for fallback: %w", err)
		}
	}
	if profile == nil && n.RecipientContactID != "" {
		resp, err := e.profileCli.GetByContact(ctx, &profilev1.GetByContactRequest{Contact: n.RecipientContactID})
		switch {
		case err == nil:
			profile = resp.GetData()
		case !frame.ErrorIsNotFound(err):
			return "", fmt.Errorf("look up recipient contact for fallback: %w", err)
		}
	}
	if profile == nil {
		logger.Debug("no recipient profile found, no email fallback")
		return "", nil
	}

	var emails []*profilev1.ContactObject
	for _, c := range reachableContacts(profile) {
		if c.GetType() == profilev1.ContactType_EMAIL {
			emails = append(emails, c)
		}
	}
	if len(emails) == 0 {
		return "", nil
	}

	optOuts := repository.OptOuts{}
	if e.optOutRepo != nil {
		ids := make([]string, 0, len(emails))
		for _, c := range emails {
			ids = append(ids, c.GetId())
		}
		var err error
		if optOuts, err = e.optOutRepo.OptedOut(ctx, ids...); err != nil {
			return "", fmt.Errorf("read email opt-outs for fallback: %w", err)
		}
	}
	if c := contactForChannelAllowed(emails, models.RouteTypeEmailForm, optOuts); c != nil {
		return c.GetId(), nil
	}
	return "", nil
}

// scheduleFallback retries a failed outbound notification once on another channel: for
// a WhatsApp send, the recipient's email address when they have one, otherwise the
// channel the integration nominated in the status extra (for example SMS when the
// recipient has no WhatsApp account). Children never fall back again; a child that
// fails marks its parent undeliverable.
func (e *NotificationStatusSave) scheduleFallback(ctx context.Context, logger *util.LogEntry,
	n *models.Notification, nStatus *models.NotificationStatus) error {
	if commonv1.STATUS(nStatus.Status) != commonv1.STATUS_FAILED || !n.OutBound {
		return nil
	}
	if n.IsFallback() {
		return e.markParentUndeliverable(ctx, logger, n)
	}
	if n.ParentID != "" {
		return nil // a reply to an inbound message does not fall back
	}

	nominated := nStatus.Extra.GetString(models.StatusExtraFallbackChannel)
	if nominated == "" || nominated == n.NotificationType {
		return nil
	}

	targets, err := e.fallbackTargets(ctx, logger, n, nominated)
	if err != nil {
		logger.WithError(err).Error("could not resolve fallback contacts")
		return err
	}

	var target *fallbackTarget
	var unavailable []string
	for i := range targets {
		exists, routeErr := e.fallbackRouteExists(ctx, n, targets[i].channel)
		if routeErr != nil {
			logger.WithError(routeErr).Error("could not look up fallback routes")
			return routeErr
		}
		if exists {
			target = &targets[i]
			break
		}
		unavailable = append(unavailable, targets[i].channel)
	}

	if target == nil {
		// Nothing else can carry it (no email address and no SMS provider): the failure
		// is final and names why, so the sender (e.g. the sign-in flow) can ask for
		// another contact instead of waiting for a retry that will never come.
		already, mergeErr := e.mergeStatusExtra(ctx, nStatus.GetID(), StatusExtraDeliveryError, data.JSONMap{
			StatusExtraDeliveryError: DeliveryErrorUnreachable,
			"fallback_unavailable":   strings.Join(unavailable, ","),
		})
		if mergeErr != nil {
			logger.WithError(mergeErr).Error("could not record the final delivery error on the status")
			return mergeErr
		}
		if !already {
			recordUndeliverable(ctx, n, undeliverableNoFallbackRoute)
		}
		logger.WithFields(map[string]any{"channel": n.NotificationType, "fallback_unavailable": unavailable,
			"contact_id": n.RecipientContactID}).
			Warn("recipient unreachable: the provider cannot deliver on this channel and no other channel can carry it")
		return nil
	}

	child := models.NewFallbackNotification(ctx, n, target.channel)
	if target.contactID != "" {
		child.RecipientContactID = target.contactID
	}

	logger = logger.WithFields(map[string]any{
		"fallback_channel":         target.channel,
		"fallback_notification_id": child.GetID(),
	})

	err = e.eventMan.Emit(ctx, NotificationSaveEvent, child)
	if err != nil {
		logger.WithError(err).Error("could not emit fallback notification save")
		return err
	}

	if _, err = e.mergeStatusExtra(ctx, nStatus.GetID(), "", data.JSONMap{
		models.StatusExtraFallbackNotificationID: child.GetID(),
		"fallback_sent_on":                       target.channel,
	}); err != nil {
		logger.WithError(err).Warn("could not record fallback notification id on parent status")
	}

	logger.Info("scheduled delivery retry on fallback channel")
	return nil
}

// markParentUndeliverable records on the parent's status that its fallback failed too,
// so a caller reading the parent sees that no channel delivered the message.
func (e *NotificationStatusSave) markParentUndeliverable(ctx context.Context, logger *util.LogEntry,
	child *models.Notification) error {
	logger = logger.WithFields(map[string]any{"parent_id": child.ParentID, "fallback_channel": child.NotificationType})
	logger.Warn("fallback delivery failed: no channel delivered the message")

	parent, err := e.NotificationRepo.GetByID(ctx, child.ParentID)
	if err != nil {
		if data.ErrorIsNoRows(err) {
			return nil
		}
		logger.WithError(err).Error("could not load the parent of a failed fallback")
		return err
	}
	parentStatus, err := e.currentStatus(ctx, parent)
	if err != nil {
		logger.WithError(err).Error("could not load the parent's status")
		return err
	}
	if parentStatus == nil || commonv1.STATUS(parentStatus.Status) != commonv1.STATUS_FAILED {
		return nil
	}
	already, err := e.mergeStatusExtra(ctx, parentStatus.GetID(), StatusExtraFallbackFailed, data.JSONMap{
		StatusExtraDeliveryError:  DeliveryErrorUnreachable,
		StatusExtraFallbackFailed: child.NotificationType,
	})
	if err != nil {
		logger.WithError(err).Error("could not record the failed fallback on the parent's status")
		return err
	}
	if !already {
		recordUndeliverable(ctx, child, undeliverableFallbackFailed)
	}
	return nil
}

// mergeStatusExtra adds updates to the stored extra of status id, keeping the keys
// already there (a late redelivery of the parent's failure must not erase the
// fallback_failed its child recorded). already reports whether the stored extra
// carried marker before, so each undeliverable message is counted once however many
// failure reports or redeliveries arrive.
func (e *NotificationStatusSave) mergeStatusExtra(ctx context.Context, id, marker string,
	updates data.JSONMap) (already bool, err error) {
	stored, err := e.notificationStatusRepo.GetByID(ctx, id)
	if err != nil {
		return false, fmt.Errorf("load status %s: %w", id, err)
	}
	extra := data.JSONMap{}
	for k, v := range stored.Extra {
		extra[k] = v
	}
	already = marker != "" && extra.GetString(marker) != ""
	for k, v := range updates {
		extra[k] = v
	}
	// Not version-checked: a redelivered status payload carries version 0.
	if _, err = e.notificationStatusRepo.SetExtra(ctx, id, extra); err != nil {
		return already, err
	}
	return already, nil
}
