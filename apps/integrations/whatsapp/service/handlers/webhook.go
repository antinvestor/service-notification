// Package handlers exposes the Cloud API webhook: subscription verification, inbound user
// messages and delivery statuses.
package handlers

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/integrations/whatsapp/config"
	"github.com/antinvestor/service-notification/apps/integrations/whatsapp/service/client"
	"github.com/antinvestor/service-notification/pkg/utility"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	channelWhatsApp = "whatsapp"
	providerTag     = "wa"
	maxWebhookBody  = 4 << 20
)

// errMalformedItem marks a webhook item that can never be processed; it is skipped,
// not redelivered.
var errMalformedItem = errors.New("malformed webhook item")

// WebhookServer handles Meta webhook traffic for every connection routed to this service.
type WebhookServer struct {
	cfg             *config.WhatsAppConfig
	notificationCli notificationv1connect.NotificationServiceClient
	whatsAppCli     *client.Client
	senders         *utility.SenderResolver
	// receiveRoutes maps the app's phone number ids to their receive routes.
	receiveRoutes map[string]string
}

// NewWebhookServer wires the webhook. senders resolves an inbound sender's number to a
// profile contact, so the number itself never leaves this service.
func NewWebhookServer(cfg *config.WhatsAppConfig, notificationCli notificationv1connect.NotificationServiceClient,
	whatsAppCli *client.Client, senders *utility.SenderResolver) *WebhookServer {
	return &WebhookServer{cfg: cfg, notificationCli: notificationCli, whatsAppCli: whatsAppCli, senders: senders,
		receiveRoutes: config.ParsePairs(cfg.ReceiveRoutes)}
}

// NewRouterV1 mounts the webhook at the same path shape the other integrations use, so a
// route's callback URL is /receive/notification/{routeID}.
func (ws *WebhookServer) NewRouterV1() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /receive/notification/{routeID}", ws.Verify)
	mux.HandleFunc("POST /receive/notification/{routeID}", ws.Receive)
	return mux
}

// receiveRoute is the receive route of a message to phoneNumberID: the number's route
// from WHATSAPP_RECEIVE_ROUTES (all of the app's numbers share its one webhook), or,
// when no map is configured, the webhook URL's route. known is false for a number the
// map does not list.
func (ws *WebhookServer) receiveRoute(urlRoute, phoneNumberID string) (route string, known bool) {
	if len(ws.receiveRoutes) == 0 {
		return urlRoute, true
	}
	route, known = ws.receiveRoutes[phoneNumberID]
	return route, known
}

func (ws *WebhookServer) writeError(ctx context.Context, w http.ResponseWriter, err error, code int) {
	util.Log(ctx).WithField("code", code).WithError(err).Error("webhook request rejected")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// connectionSecrets returns the app secret and verify token for a route: the env values
// when set, otherwise the connection's stored credentials.
func (ws *WebhookServer) connectionSecrets(ctx context.Context, routeID string) (appSecret, verifyToken string) {
	appSecret, verifyToken = ws.cfg.AppSecret, ws.cfg.VerifyToken
	if appSecret != "" && verifyToken != "" {
		return appSecret, verifyToken
	}

	creds, err := ws.whatsAppCli.Credentials().ResolveByName(ctx, routeID)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("route_id", routeID).Debug("no stored credentials for route, using service defaults")
		return appSecret, verifyToken
	}
	if appSecret == "" {
		appSecret = creds[client.CredentialAppSecret]
	}
	if verifyToken == "" {
		verifyToken = creds[client.CredentialVerifyToken]
	}
	return appSecret, verifyToken
}

// Verify answers the subscription handshake Meta performs when a webhook URL is registered.
func (ws *WebhookServer) Verify(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	routeID := r.PathValue("routeID")
	query := r.URL.Query()

	_, verifyToken := ws.connectionSecrets(ctx, routeID)
	if verifyToken == "" {
		ws.writeError(ctx, w, errors.New("webhook verify token is not configured"), http.StatusForbidden)
		return
	}

	if query.Get("hub.mode") != "subscribe" ||
		subtle.ConstantTimeCompare([]byte(query.Get("hub.verify_token")), []byte(verifyToken)) != 1 {
		ws.writeError(ctx, w, errors.New("webhook verification failed"), http.StatusForbidden)
		return
	}

	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(query.Get("hub.challenge")))
}

// Receive ingests one webhook delivery. A malformed item (no sender or id, a sender
// profile cannot hold) is logged and skipped. A transient failure (profile or the
// notification service unavailable) answers 503 after the rest of the batch is
// processed, so Meta redelivers the payload; inbound ids are derived from the wamid,
// so items already forwarded are deduplicated by the notification service.
func (ws *WebhookServer) Receive(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	routeID := r.PathValue("routeID")
	log := util.Log(ctx).WithField("route_id", routeID)

	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody))
	if err != nil {
		ws.writeError(ctx, w, err, http.StatusBadRequest)
		return
	}

	// Every delivery must be signed. Without an app secret nothing can be
	// verified, so nothing is accepted: 503 tells Meta to redeliver once the
	// secret is configured, and an unsigned call never reaches a consumer.
	appSecret, _ := ws.connectionSecrets(ctx, routeID)
	if appSecret == "" {
		ws.writeError(ctx, w, errors.New("webhook app secret is not configured"), http.StatusServiceUnavailable)
		return
	}
	if !client.VerifySignature(appSecret, body, r.Header.Get(client.SignatureHeader)) {
		ws.writeError(ctx, w, errors.New("invalid webhook signature"), http.StatusUnauthorized)
		return
	}

	var payload client.WebhookPayload
	if err = json.Unmarshal(body, &payload); err != nil {
		ws.writeError(ctx, w, err, http.StatusBadRequest)
		return
	}

	messages, statuses, failures, retries := 0, 0, 0, 0
	record := func(handleErr error, kind, wamid string) {
		if handleErr == nil {
			return
		}
		failures++
		entry := log.WithError(handleErr).WithField("wamid", wamid)
		if !errors.Is(handleErr, errMalformedItem) && utility.IsTransient(handleErr) {
			retries++
			entry.Warn("could not process " + kind + ", asking Meta to redeliver")
			return
		}
		entry.Error("could not process " + kind + ", skipping")
	}
	for _, entry := range payload.Entry {
		for _, change := range entry.Changes {
			value := change.Value
			msgRoute, known := ws.receiveRoute(routeID, value.Metadata.PhoneNumberID)
			for _, msg := range value.Messages {
				messages++
				if !known {
					log.WithField("phone_number_id", value.Metadata.PhoneNumberID).
						Warn("inbound message to a phone number with no receive route, dropped")
					continue
				}
				record(ws.handleMessage(ctx, msgRoute, value, msg), "inbound message", msg.ID)
			}
			for _, status := range value.Statuses {
				statuses++
				record(ws.handleStatus(ctx, routeID, status), "delivery status", status.ID)
			}
		}
	}

	log.WithFields(map[string]any{"messages": messages, "statuses": statuses, "failures": failures, "retries": retries}).
		Debug("webhook payload processed")

	code := http.StatusOK
	if retries > 0 {
		code = http.StatusServiceUnavailable
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]int{"messages": messages, "statuses": statuses, "failures": failures, "retries": retries})
}

// contactName finds the display name Meta sent alongside the message, if any.
func contactName(contacts []client.Contact, waID string) string {
	for _, c := range contacts {
		if c.WaID == waID {
			return c.Profile.Name
		}
	}
	if len(contacts) == 1 {
		return contacts[0].Profile.Name
	}
	return ""
}

// Inbound payload keys: the metadata of an inbound WhatsApp message, persisted with the
// notification (extras are not stored) for the consumer of the rx route.
const (
	PayloadWamid         = "wamid"
	PayloadMessageType   = "message_type"
	PayloadTimestamp     = "timestamp"
	PayloadReplyPayload  = "reply_payload"
	PayloadContextWamid  = "context_wamid"
	PayloadProfileName   = "profile_name"
	PayloadPhoneNumberID = "phone_number_id"
	PayloadMediaID       = "media_id"
	PayloadMediaMimeType = "media_mime_type"
	PayloadMediaFilename = "media_filename"
	PayloadLatitude      = "latitude"
	PayloadLongitude     = "longitude"
	PayloadErrors        = "errors"
)

// inboundPayload is the notification payload of an inbound message. It never holds the
// sender's number.
func inboundPayload(value client.ChangeValue, msg client.Message) map[string]any {
	payload := map[string]any{
		PayloadWamid:         msg.ID,
		PayloadTimestamp:     msg.Timestamp,
		PayloadMessageType:   msg.Type,
		PayloadPhoneNumberID: value.Metadata.PhoneNumberID,
	}
	if name := contactName(value.Contacts, msg.From); name != "" {
		payload[PayloadProfileName] = name
	}
	if msg.Context != nil && msg.Context.ID != "" {
		payload[PayloadContextWamid] = msg.Context.ID
	}
	if media := msg.MediaRef(); media != nil {
		payload[PayloadMediaID] = media.ID
		payload[PayloadMediaMimeType] = media.MimeType
		if media.Filename != "" {
			payload[PayloadMediaFilename] = media.Filename
		}
	}
	if reply := msg.ReplyPayload(); reply != "" {
		payload[PayloadReplyPayload] = reply
	}
	if msg.Location != nil {
		payload[PayloadLatitude] = msg.Location.Latitude
		payload[PayloadLongitude] = msg.Location.Longitude
	}
	if len(msg.Errors) > 0 {
		errs := make([]any, 0, len(msg.Errors))
		for _, e := range msg.Errors {
			errs = append(errs, strconv.Itoa(e.Code)+" "+e.Title)
		}
		payload[PayloadErrors] = errs
	}
	return payload
}

func (ws *WebhookServer) handleMessage(ctx context.Context, routeID string, value client.ChangeValue, msg client.Message) error {
	if msg.From == "" || msg.ID == "" {
		return fmt.Errorf("%w: message has no sender or id", errMalformedItem)
	}

	sender, err := ws.senders.ResolveForRoute(ctx, routeID, "+"+client.NormaliseMSISDN(msg.From))
	if err != nil {
		return fmt.Errorf("resolve sender: %w", err)
	}

	payload, err := structpb.NewStruct(inboundPayload(value, msg))
	if err != nil {
		return fmt.Errorf("%w: %w", errMalformedItem, err)
	}

	notification := &notificationv1.Notification{
		Id:      utility.DeterministicID(providerTag, msg.ID),
		Source:  sender.ContactLink(),
		Type:    channelWhatsApp,
		Data:    msg.Body(),
		RouteId: routeID,
		Payload: payload,
	}

	return utility.ForwardInbound(ctx, ws.notificationCli, notification)
}

func (ws *WebhookServer) handleStatus(ctx context.Context, routeID string, status client.Status) error {
	if status.ID == "" {
		return fmt.Errorf("%w: status has no message id", errMalformedItem)
	}

	extraData := map[string]any{
		"route":     routeID,
		"timestamp": status.Timestamp,
		"status":    status.Status,
	}
	if status.Conversation != nil {
		extraData["conversation_id"] = status.Conversation.ID
		extraData["conversation_origin"] = status.Conversation.Origin.Type
	}
	if status.Pricing != nil {
		extraData["billable"] = status.Pricing.Billable
		extraData["pricing_category"] = status.Pricing.Category
	}

	state, internalStatus := commonv1.STATE_ACTIVE, commonv1.STATUS_UNKNOWN
	switch status.Status {
	case "sent":
		internalStatus = commonv1.STATUS_IN_PROCESS
	case "delivered":
		state, internalStatus = commonv1.STATE_INACTIVE, commonv1.STATUS_SUCCESSFUL
	case "read":
		state, internalStatus = commonv1.STATE_INACTIVE, commonv1.STATUS_SUCCESSFUL
		extraData["read"] = true
	case "failed":
		state, internalStatus = commonv1.STATE_INACTIVE, commonv1.STATUS_FAILED
		for i, e := range status.Errors {
			extraData["error_"+strconv.Itoa(i)] = strconv.Itoa(e.Code) + " " + e.Title + " " + e.ErrorData.Details
			if i == 0 {
				extraData["error"] = e.Title
				extraData["error_code"] = e.Code
				if fallback := client.StatusFallback(e.Code); fallback != "" {
					extraData["fallback_channel"] = fallback
				}
			}
		}
	default:
		// "deleted" and unknown statuses are recorded but do not move the lifecycle.
	}

	extra, err := structpb.NewStruct(extraData)
	if err != nil {
		return fmt.Errorf("%w: %w", errMalformedItem, err)
	}

	_, err = ws.notificationCli.StatusUpdate(ctx, &commonv1.StatusUpdateRequest{
		State:      state,
		Status:     internalStatus,
		ExternalId: status.ID,
		Extras:     extra,
	})
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			util.Log(ctx).WithField("wamid", status.ID).Debug("status for a message this service did not send, ignoring")
			return nil
		}
		return err
	}
	return nil
}
