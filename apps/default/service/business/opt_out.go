package business

import (
	"context"
	"fmt"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/pkg/optout"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/util"
)

// PayloadKeyOptOut is set on an inbound notification whose text was an opt-out or
// opt-in keyword ("opt_out" or "opt_in"), so the consumer can confirm it to the sender.
const PayloadKeyOptOut = "opt_out"

// PayloadKeyMessageType is the inbound payload key with the provider's message type
// (WhatsApp: text, interactive, button, image, ...). SMS has none: always text.
const PayloadKeyMessageType = "message_type"

// WithOptOuts records inbound STOP/START keywords as platform-wide channel opt-outs.
func WithOptOuts(repo repository.OptOutRepository) Option {
	return func(nb *notificationBusiness) { nb.optOuts = repo }
}

// optOutChannels are the channels an inbound keyword opts out of.
var optOutChannels = map[string]bool{models.RouteTypeWhatsAppForm: true, models.RouteTypeSMSForm: true}

// applyOptOutKeyword records (or removes) the sender's opt-out when an inbound WhatsApp
// or SMS message is, as a whole, an opt-out (opt-in) keyword. The message itself still
// flows to its consumer, marked with PayloadKeyOptOut.
func (nb *notificationBusiness) applyOptOutKeyword(ctx context.Context, n *models.Notification) error {
	if nb.optOuts == nil || n.OutBound || n.SenderContactID == "" || !optOutChannels[n.NotificationType] {
		return nil
	}
	// Only typed text counts: a button or list reply, a caption or a location titled
	// "Stop" is a menu choice, not an opt-out.
	if messageType, ok := n.Payload[PayloadKeyMessageType].(string); ok && messageType != "" && messageType != "text" {
		return nil
	}
	action := optout.Classify(n.Message)
	if action == optout.None {
		return nil
	}
	// A provider redelivery of a message already stored is not applied again: a STOP
	// redelivered after a later START must not opt the contact out again.
	if existing, err := nb.notificationRepo.GetByID(ctx, n.GetID()); err == nil && existing != nil {
		return nil
	} else if err != nil && !data.ErrorIsNoRows(err) {
		return fmt.Errorf("check for a redelivered keyword: %w", err)
	}

	var err error
	switch action {
	case optout.OptOut:
		err = nb.optOuts.OptOut(ctx, n.SenderContactID, n.NotificationType, optout.Normalise(n.Message), n.GetID())
	case optout.OptIn:
		err = nb.optOuts.OptIn(ctx, n.SenderContactID, n.NotificationType)
	}
	if err != nil {
		return fmt.Errorf("apply %s keyword: %w", action, err)
	}

	if n.Payload == nil {
		n.Payload = map[string]any{}
	}
	n.Payload[PayloadKeyOptOut] = action.String()
	util.Log(ctx).WithFields(map[string]any{
		"contact_id":      n.SenderContactID,
		"channel":         n.NotificationType,
		"action":          action.String(),
		"notification_id": n.GetID(),
	}).Info("contact channel preference updated from inbound keyword")
	return nil
}
