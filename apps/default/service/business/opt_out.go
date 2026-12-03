package business

import (
	"context"
	"fmt"
	"strings"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/pkg/optout"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
)

// PayloadKeyOptOut is set on an inbound notification whose text was an opt-out or
// opt-in keyword ("opt_out" or "opt_in"), so the consumer can confirm it to the sender.
const PayloadKeyOptOut = "opt_out"

// PayloadKeyMessageType is the inbound payload key with the provider's message type
// (WhatsApp: text, interactive, button, image, ...). SMS has none: always text.
const PayloadKeyMessageType = "message_type"

// WithOptOuts records inbound STOP/START keywords as platform-wide channel opt-outs.
// providers are the service accounts (service_name claim or client id) of the
// provider integrations: only their inbound messages may change an opt-out.
func WithOptOuts(repo repository.OptOutRepository, providers ...string) Option {
	return func(nb *notificationBusiness) {
		nb.optOuts = repo
		nb.inboundProviders = map[string]struct{}{}
		for _, p := range providers {
			if p = strings.TrimSpace(p); p != "" {
				nb.inboundProviders[p] = struct{}{}
			}
		}
	}
}

// callerIsInboundProvider reports whether the caller is a provider integration's
// internal service account. A tenant user or another service with notification_send
// can call Receive too, and must not opt arbitrary contacts out or in.
func (nb *notificationBusiness) callerIsInboundProvider(ctx context.Context) bool {
	claims := security.ClaimsFromContext(ctx)
	if claims == nil || !claims.IsInternalSystem() {
		return false
	}
	for _, id := range []string{claims.GetServiceName(), claims.Subject} {
		if _, ok := nb.inboundProviders[strings.TrimSpace(id)]; ok && id != "" {
			return true
		}
	}
	return false
}

// keywordRoute reports whether the inbound message names a live receive route of its
// own channel that the caller can see (the route lookup runs in the caller's tenancy).
func (nb *notificationBusiness) keywordRoute(ctx context.Context, n *models.Notification) (bool, error) {
	if n.RouteID == "" || nb.routeRepo == nil {
		return false, nil
	}
	route, err := nb.routeRepo.GetByID(ctx, n.RouteID)
	if err != nil {
		if data.ErrorIsNoRows(err) || frame.ErrorIsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("look up the inbound route: %w", err)
	}
	if route.DeletedAt.Valid || (route.Mode != models.RouteModeReceive && route.Mode != models.RouteModeTransceive) {
		return false, nil
	}
	return route.RouteType == n.NotificationType, nil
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
	// Only a provider integration, for a message that arrived on one of its receive
	// routes, speaks for the contact.
	if !nb.callerIsInboundProvider(ctx) {
		util.Log(ctx).WithField("notification_id", n.GetID()).Info("opt-out keyword ignored: caller is not a provider integration")
		return nil
	}
	if ok, err := nb.keywordRoute(ctx, n); err != nil {
		return err
	} else if !ok {
		util.Log(ctx).WithField("notification_id", n.GetID()).Info("opt-out keyword ignored: no live receive route of the channel")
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
