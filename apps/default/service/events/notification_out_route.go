package events

import (
	"context"
	"errors"
	"fmt"
	"slices"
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
)

// NotificationOutRouteEvent is the event name for routing outgoing notifications
const NotificationOutRouteEvent = "notification.out.route"

type NotificationOutRoute struct {
	eventMan events.Manager

	profileCli       profilev1connect.ProfileServiceClient
	notificationRepo repository.NotificationRepository
	routeRepo        repository.RouteRepository
	optOutRepo       repository.OptOutRepository
	// priorityPartition, when set, is the partition whose send routes carry sign-in
	// codes (OptOutExempt sends) from every partition: the platform's own number.
	priorityPartition string
}

// WithPriorityRoutePartition makes sign-in codes from every partition go out on the
// send routes of partition (e.g. the platform's WhatsApp number), falling back to the
// sending partition's own routes when it has none for the channel.
func (event *NotificationOutRoute) WithPriorityRoutePartition(partition string) *NotificationOutRoute {
	event.priorityPartition = partition
	return event
}

// priorityRouteChannels are the channels whose sign-in codes leave from the priority
// partition: the platform's WhatsApp number. Email codes keep their partition's sender.
var priorityRouteChannels = []string{models.RouteTypeWhatsAppForm}

// PriorityChannels keeps, in order, the channels of channels that the priority
// partition carries.
func PriorityChannels(channels []string) []string {
	var out []string
	for _, ch := range channels {
		if slices.Contains(priorityRouteChannels, ch) {
			out = append(out, ch)
		}
	}
	return out
}

// routeNotification picks the send route: a sign-in code first tries the priority
// partition's routes, everything else (and a code it cannot place) the
// notification's own partition.
func (event *NotificationOutRoute) routeNotification(ctx context.Context, n *models.Notification,
	channelTypes []string) (*models.Route, string, bool, error) {
	route, channel, fallback, err := event.pickRoute(ctx, n, channelTypes)
	if err != nil {
		return nil, "", false, err
	}
	if !event.routeAllowed(n, route, channel) {
		util.Log(ctx).WithFields(map[string]any{
			"notification_id": n.GetID(), "route_id": route.GetID(),
			"tenant_id": n.TenantID, "partition_id": n.PartitionID,
			"route_tenant_id": route.TenantID, "route_partition_id": route.PartitionID,
		}).Warn("notification names a route of another partition; refused")
		return nil, "", false, fmt.Errorf("%w: route %s", ErrRouteNotAllowed, route.GetID())
	}
	return route, channel, fallback, nil
}

// ErrRouteNotAllowed is returned for a route the notification may not be sent on: one
// owned by another partition, other than the platform's route for sign-in codes.
var ErrRouteNotAllowed = errors.New("route belongs to another partition")

// routeAllowed reports whether n may leave on route: a route of n's own partition, or, for
// a sign-in code, the priority partition's route of a priority channel. The integration
// sends with the credentials of the partition owning the route, so a notification must
// never name another partition's route.
func (event *NotificationOutRoute) routeAllowed(n *models.Notification, route *models.Route, channel string) bool {
	if route.TenantID == n.TenantID && route.PartitionID == n.PartitionID {
		return true
	}
	return event.priorityPartition != "" && route.PartitionID == event.priorityPartition && n.OptOutExempt &&
		slices.Contains(priorityRouteChannels, channel)
}

// pickRoute chooses the route as routeNotification describes, before its partition is
// checked.
func (event *NotificationOutRoute) pickRoute(ctx context.Context, n *models.Notification,
	channelTypes []string) (*models.Route, string, bool, error) {
	priorityChannels := PriorityChannels(channelTypes)
	if event.priorityPartition != "" && n.OptOutExempt && n.RouteID == "" && n.PartitionID != event.priorityPartition &&
		len(priorityChannels) > 0 && (n.NotificationType == "" || slices.Contains(priorityChannels, n.NotificationType)) {
		probe := *n
		probe.PartitionID = event.priorityPartition
		route, channel, fallback, err := routeWithChannelPreference(
			repository.SystemScope(ctx, "platform route for a sign-in code"), event.routeRepo,
			models.RouteModeTransmit, &probe, priorityChannels)
		switch {
		case err == nil:
			n.NotificationType = probe.NotificationType
			return route, channel, fallback, nil
		case !errors.Is(err, ErrNoRouteMatched):
			return nil, "", false, err
		}
	}
	return routeWithChannelPreference(ctx, event.routeRepo, models.RouteModeTransmit, n, channelTypes)
}

// NewNotificationOutRoute creates a new NotificationOutRoute event handler
// stepRoutedForQueue is the status step the routing step records once it routed.
const stepRoutedForQueue = repository.StepRoutedForQueue

func NewNotificationOutRoute(ctx context.Context, eventMan events.Manager, profileCli profilev1connect.ProfileServiceClient,
	notificationRepo repository.NotificationRepository, routeRepo repository.RouteRepository,
	optOutRepo repository.OptOutRepository) *NotificationOutRoute {

	return &NotificationOutRoute{
		eventMan:         eventMan,
		profileCli:       profileCli,
		notificationRepo: notificationRepo,
		routeRepo:        routeRepo,
		optOutRepo:       optOutRepo,
	}
}

func (event *NotificationOutRoute) Name() string {
	return NotificationOutRouteEvent
}

func (event *NotificationOutRoute) PayloadType() any {
	pType := ""
	return &pType
}

func (event *NotificationOutRoute) Validate(ctx context.Context, payload any) error {
	if _, ok := payload.(*string); !ok {
		return errors.New(" payload is not of type string")
	}

	return nil
}

func (event *NotificationOutRoute) Execute(ctx context.Context, payload any) error {

	notificationId := *payload.(*string)

	logger := util.Log(ctx).WithFields(map[string]any{"type": event.Name(), "notification_id": notificationId})
	defer logger.Release()
	logger.Debug("event handler started")

	n, err := event.notificationRepo.GetByID(ctx, notificationId)
	if err != nil {
		logger.WithError(err).Error("could not get notification from db")
		return err
	}

	// A redelivered or duplicated routing step must not route twice once routing is done.
	if n.RoutedAt != nil {
		logger.Debug("notification already routed, skipping duplicate")
		return nil
	}

	profileObj, done, err := event.recipientProfile(ctx, logger, n)
	if err != nil || done {
		return err
	}

	// Profile-addressed notifications without a contact are routed by the profile's reachable
	// contacts (verified first); the chosen contact is pinned on the notification so the
	// integration delivers to exactly that contact.
	var profileContacts []*profilev1.ContactObject
	profileAddressed := n.RecipientContactID == ""
	resolveProfileContact := profileAddressed && n.RouteID == ""

	if profileAddressed {
		profileContacts = reachableContacts(profileObj)
	}

	// Channels the recipient opted out of (an inbound STOP) are skipped; a reply within
	// the customer-service window to the sender's own inbound message is exempt.
	optOuts, err := event.recipientOptOuts(ctx, n, profileContacts)
	if err != nil {
		logger.WithError(err).Error("could not read recipient opt-outs")
		return err
	}

	var channelTypes []string
	var forcedOptOut string
	if resolveProfileContact {
		channelTypes, forcedOptOut = profileChannels(n, profileContacts, optOuts)
	} else {
		channelTypes, forcedOptOut = contactChannels(n, filterContactFromProfileByID(profileObj, n.RecipientContactID), optOuts)
	}

	if forcedOptOut != "" {
		return event.failOptedOut(ctx, logger, n, forcedOptOut)
	}

	route, channel, fallback, err := event.routeNotification(ctx, n, channelTypes)
	if err != nil {
		logger.WithError(err).Error("could not route notification")

		if errors.Is(err, ErrNoRouteMatched) || errors.Is(err, ErrRouteNotAllowed) {
			extra := data.JSONMap{
				"error": err.Error(),
				"step":  "route_notification",
			}
			if resolveProfileContact && len(profileContacts) == 0 {
				extra["error"] = "recipient profile has no reachable contact"
				extra["step"] = "resolve_recipient_contact"
				extra["cause"] = err.Error()
			}
			nStatus := models.NotificationStatus{
				NotificationID: n.GetID(),
				State:          int32(commonv1.STATE_INACTIVE),
				Status:         int32(commonv1.STATUS_FAILED),
				Extra:          extra,
			}

			nStatus.GenID(ctx)

			err = event.eventMan.Emit(ctx, NotificationStatusSaveEvent, &nStatus)
			if err != nil {
				logger.WithError(err).Error("could not emit status for save")
				return err
			}

			return nil

		}

		return err
	}

	n.RouteID = route.ID
	updateColumns := []string{"route_id", "notification_type"}
	pinned, optedOut := pinRecipientContact(n, profileAddressed, profileContacts, channel, optOuts)
	if optedOut {
		return event.failOptedOut(ctx, logger, n, channel)
	}
	if pinned {
		updateColumns = append(updateColumns, "recipient_contact_id")
	}
	// Record the route and mark the notification routed in one conditional update: of
	// several deliveries of this step (redelivery, a sweep after a long backlog) only the
	// first gets here and hands it to delivery; the others stop.
	marker, marked, err := event.notificationRepo.MarkRouted(ctx, n.GetID(), routedColumns(n, updateColumns))
	if err != nil {
		logger.WithError(err).Error("could not save routed notification to db")
		return err
	}
	if !marked {
		logger.Debug("notification routed by another delivery of this step, skipping")
		return nil
	}

	err = event.eventMan.Emit(ctx, NotificationOutQueueEvent, n.GetID())
	if err != nil {
		logger.WithError(err).Error("could not queue out notification")
		// Undo our mark so the redelivered step (or the sweeper, the claim still stands)
		// routes it; otherwise the notification would be marked routed but never sent.
		if unmarkErr := event.notificationRepo.UnmarkRouted(ctx, n.GetID(), marker); unmarkErr != nil {
			logger.WithError(unmarkErr).Error("NOT DELIVERED: the delivery step could not be emitted and the routed mark could not be undone; neither redelivery, the sweeper nor Release will send it, so it must be resent")
		}
		return err
	}

	statusExtra := data.JSONMap{
		"step":    stepRoutedForQueue,
		"channel": channel,
	}
	if fallback {
		statusExtra["channel_fallback"] = true
		logger.WithFields(map[string]any{"channel": channel, "route_id": route.ID}).
			Info("preferred channel has no route in partition, using fallback channel")
	}

	nStatus := models.NotificationStatus{
		NotificationID: n.GetID(),
		State:          int32(commonv1.STATE_ACTIVE),
		Status:         int32(commonv1.STATUS_QUEUED),
		Extra:          statusExtra,
	}

	nStatus.GenID(ctx)

	// Queue out notification status for further processing
	err = event.eventMan.Emit(ctx, NotificationStatusSaveEvent, &nStatus)
	if err != nil {
		logger.WithError(err).Error("could not emit status for save")
		return err
	}

	logger.Debug("event handler completed successfully")
	return nil
}

// recipientProfile loads the recipient's profile: by profile id, else by contact id (an
// unlinked contact comes back as a synthetic profile without an id holding just that
// contact). A profile id that names no profile falls back to the contact id when one is
// given: a caller may address a payer by both, and a contact need not have a profile.
// done reports that the notification was failed and routing stops.
func (event *NotificationOutRoute) recipientProfile(ctx context.Context, logger *util.LogEntry,
	n *models.Notification) (profile *profilev1.ProfileObject, done bool, err error) {
	fail := func(reason, step string) (*profilev1.ProfileObject, bool, error) {
		nStatus := models.NotificationStatus{
			NotificationID: n.GetID(),
			State:          int32(commonv1.STATE_INACTIVE),
			Status:         int32(commonv1.STATUS_FAILED),
			Extra:          data.JSONMap{"error": reason, "step": step},
		}
		nStatus.GenID(ctx)
		_ = event.eventMan.Emit(ctx, NotificationStatusSaveEvent, &nStatus)
		return nil, true, nil
	}

	if n.RecipientProfileID != "" {
		p, profileErr := event.profileCli.GetById(ctx, &profilev1.GetByIdRequest{Id: n.RecipientProfileID})
		switch {
		case profileErr == nil:
			return p.GetData(), false, nil
		case !frame.ErrorIsNotFound(profileErr):
			logger.WithError(profileErr).Error("could not get profile by id")
			return nil, false, profileErr
		case n.RecipientContactID == "":
			logger.WithError(profileErr).Error("could not get profile by id")
			return fail("profile not found", "lookup_profile_by_id")
		default:
			logger.WithField("recipient_profile_id", n.RecipientProfileID).
				Info("recipient profile not found; routing by the recipient contact")
		}
	}

	if n.RecipientContactID == "" {
		logger.Error("recipient contact id is empty")
		return fail("recipient contact id is empty", "validate_recipient")
	}

	p, profileErr := event.profileCli.GetByContact(ctx, &profilev1.GetByContactRequest{Contact: n.RecipientContactID})
	if profileErr != nil {
		logger.WithError(profileErr).Error("could not get profile by contact")
		if frame.ErrorIsNotFound(profileErr) {
			return fail("profile not found for contact", "lookup_profile_by_contact")
		}
		return nil, false, profileErr
	}
	return p.GetData(), false, nil
}

// pinRecipientContact pins, for a profile-addressed notification, the first contact that
// can be reached on channel and did not opt out of it. optedOut reports that the routed
// channel may not be used: the profile's contacts for it all opted out, or the addressed
// contact did.
func pinRecipientContact(n *models.Notification, profileAddressed bool, contacts []*profilev1.ContactObject,
	channel string, optOuts repository.OptOuts) (pinned, optedOut bool) {
	if !profileAddressed {
		return false, optOuts.Has(n.RecipientContactID, channel)
	}
	if contact := contactForChannelAllowed(contacts, channel, optOuts); contact != nil {
		n.RecipientContactID = contact.GetId()
		return true, false
	}
	return false, contactForChannel(contacts, channel) != nil
}

// profileChannels returns the channels a profile-addressed notification may use, and
// the channel to fail it on when it is forced onto (or only has) channels its contacts
// opted out of.
func profileChannels(n *models.Notification, contacts []*profilev1.ContactObject,
	optOuts repository.OptOuts) (channels []string, optedOut string) {
	channels = channelTypesForContactsAllowed(contacts, optOuts)
	all := channelTypesForContacts(contacts)
	switch {
	// An explicit channel every reachable contact opted out of is not replaced by
	// another channel: the send fails.
	case n.NotificationType != "" && slices.Contains(all, n.NotificationType) && !slices.Contains(channels, n.NotificationType):
		return channels, n.NotificationType
	case len(channels) == 0 && len(all) > 0:
		// Every reachable channel is opted out.
		return channels, all[0]
	}
	return channels, ""
}

// contactChannels is profileChannels for a notification addressed to one contact.
func contactChannels(n *models.Notification, contact *profilev1.ContactObject,
	optOuts repository.OptOuts) (channels []string, optedOut string) {
	var contactType profilev1.ContactType
	if contact != nil {
		contactType = contact.GetType()
	}
	all := channelTypesForContact(contactType)
	channels = allowedChannels(all, n.RecipientContactID, optOuts)
	switch {
	case n.RouteID == "" && n.NotificationType != "" && optOuts.Has(n.RecipientContactID, n.NotificationType) &&
		slices.Contains(all, n.NotificationType):
		return channels, n.NotificationType
	case len(channels) == 0 && len(all) > 0:
		return channels, all[0]
	}
	return channels, ""
}

// replyWindow is how long after an inbound message a reply to it may reach a contact
// that opted out (Meta's customer-service window).
const replyWindow = 24 * time.Hour

// StepOptOut is the status step of a send refused because the recipient opted out.
const StepOptOut = "opt_out"

// recipientOptOuts returns the opt-outs of the notification's recipient contacts, less
// the one exemption: a reply (ParentID) to an inbound message the same contact sent on
// that channel less than replyWindow ago.
func (event *NotificationOutRoute) recipientOptOuts(ctx context.Context, n *models.Notification,
	profileContacts []*profilev1.ContactObject) (repository.OptOuts, error) {
	if event.optOutRepo == nil || n.OptOutExempt {
		// A sign-in code (OptOutExempt) reaches the contact whatever they opted out of.
		return repository.OptOuts{}, nil
	}
	ids := []string{n.RecipientContactID}
	for _, c := range profileContacts {
		ids = append(ids, c.GetId())
	}
	optOuts, err := event.optOutRepo.OptedOut(ctx, ids...)
	if err != nil || len(optOuts) == 0 || n.ParentID == "" {
		return optOuts, err
	}

	// The inbound message may belong to another partition (the integration's); it is
	// read by id under the system scope and only exempts its own sender and channel.
	parent, err := event.notificationRepo.GetByID(repository.SystemScope(ctx, "reply window of an opted-out contact"), n.ParentID)
	if err != nil {
		if data.ErrorIsNoRows(err) || frame.ErrorIsNotFound(err) {
			return optOuts, nil
		}
		return nil, fmt.Errorf("read replied-to notification: %w", err)
	}
	if parent.OutBound || parent.SenderContactID == "" || time.Since(parent.CreatedAt) >= replyWindow {
		return optOuts, nil
	}
	// The reply must come from the partition that owns the route the message arrived
	// on (the inbound notification itself is stored in the integration's partition),
	// and only one reply per message is let through: the confirmation, not a stream.
	ownsRoute, err := event.replyFromRoutePartition(ctx, parent, n)
	if err != nil {
		return nil, err
	}
	if !ownsRoute {
		return optOuts, nil
	}
	first, err := event.notificationRepo.FirstReplyID(ctx, parent.GetID(), n.PartitionID)
	if err != nil {
		return nil, err
	}
	if first != "" && first != n.GetID() {
		return optOuts, nil
	}
	// Only the opt-out message itself, or a message the contact chose to send after
	// opting out, opens the window: replies to older messages stay blocked.
	record := optOuts.Get(parent.SenderContactID, parent.NotificationType)
	if record == nil || (record.NotificationID != parent.GetID() && parent.CreatedAt.Before(record.CreatedAt)) {
		return optOuts, nil
	}
	exempt := make(map[string]*models.ContactOptOut, len(optOuts[parent.SenderContactID]))
	for ch, rec := range optOuts[parent.SenderContactID] {
		if ch != parent.NotificationType {
			exempt[ch] = rec
		}
	}
	optOuts[parent.SenderContactID] = exempt
	return optOuts, nil
}

// replyFromRoutePartition reports whether n is sent from the partition owning the
// receive route parent arrived on.
func (event *NotificationOutRoute) replyFromRoutePartition(ctx context.Context, parent, n *models.Notification) (bool, error) {
	if parent.RouteID == "" || n.PartitionID == "" {
		return false, nil
	}
	if parent.PartitionID == n.PartitionID {
		return true, nil
	}
	route, err := event.routeRepo.GetByID(repository.SystemScope(ctx, "route of a replied-to message"), parent.RouteID)
	if err != nil {
		if data.ErrorIsNoRows(err) || frame.ErrorIsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("read the replied-to message's route: %w", err)
	}
	return route.PartitionID == n.PartitionID, nil
}

// failOptedOut ends a send whose channel the recipient opted out of. There is no
// fallback to another channel.
func (event *NotificationOutRoute) failOptedOut(ctx context.Context, logger *util.LogEntry, n *models.Notification, channel string) error {
	logger.WithFields(map[string]any{"channel": channel, "contact_id": n.RecipientContactID}).
		Info("recipient opted out of the channel, not sending")
	nStatus := models.NotificationStatus{
		NotificationID: n.GetID(),
		State:          int32(commonv1.STATE_INACTIVE),
		Status:         int32(commonv1.STATUS_FAILED),
		Extra: data.JSONMap{
			"error":   "recipient opted out of " + channel,
			"step":    StepOptOut,
			"channel": channel,
		},
	}
	nStatus.GenID(ctx)
	return event.eventMan.Emit(ctx, NotificationStatusSaveEvent, &nStatus)
}

// routedColumns returns the routing result columns to record with the routed marker.
func routedColumns(n *models.Notification, names []string) map[string]any {
	columns := make(map[string]any, len(names))
	for _, column := range names {
		switch column {
		case "route_id":
			columns[column] = n.RouteID
		case "notification_type":
			columns[column] = n.NotificationType
		case "recipient_contact_id":
			columns[column] = n.RecipientContactID
		}
	}
	return columns
}
