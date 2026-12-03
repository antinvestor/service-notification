package handlers

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/integrations/africastalking/service/client"
	"github.com/antinvestor/service-notification/pkg/apperrors"
	"github.com/antinvestor/service-notification/pkg/utility"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/types/known/structpb"
)

type ATServer struct {
	// CallbackToken is the service-wide callback secret (AFRICASTALKING_CALLBACK_TOKEN).
	CallbackToken     string
	ProfileCli        profilev1connect.ProfileServiceClient
	NotificationCli   notificationv1connect.NotificationServiceClient
	AfricasTalkingCli *client.Client
	// Senders resolves an incoming SMS sender's number to a profile contact.
	Senders *utility.SenderResolver
}

func NewATServer(
	profileCli profilev1connect.ProfileServiceClient,
	notificationCli notificationv1connect.NotificationServiceClient,
	africasTalkingCli *client.Client,
	senders *utility.SenderResolver,
) *ATServer {
	return &ATServer{
		ProfileCli:        profileCli,
		NotificationCli:   notificationCli,
		AfricasTalkingCli: africasTalkingCli,
		Senders:           senders,
	}
}

func (ps *ATServer) writeError(ctx context.Context, w http.ResponseWriter, err error, code int) {
	w.Header().Set("Content-Type", "application/json")

	log := util.Log(ctx).
		WithField("code", code)

	log.WithError(err).Error("internal service error")
	w.WriteHeader(code)

	err = json.NewEncoder(w).Encode(fmt.Sprintf(" internal processing err message: %v", err))
	if err != nil {
		log.WithError(err).Error("could not write error to response")
	}
}

func (ps *ATServer) NewRouterV1() *http.ServeMux {
	userServeMux := http.NewServeMux()

	userServeMux.HandleFunc("/receive/notification/{routeID}", ps.ReceiveNotification)
	return userServeMux
}

func (ps *ATServer) ReceiveNotification(rw http.ResponseWriter, req *http.Request) {
	ctx := req.Context()

	routeID := req.PathValue("routeID")

	if routeID == "" {
		ps.writeError(ctx, rw, apperrors.ErrMissingRequiredData.Extend("route id is required"), http.StatusBadRequest)
		return
	}

	// Africa's Talking does not sign callbacks, so the callback URL carries a secret.
	// Without one configured nothing is accepted: an unauthenticated callback could
	// create profile contacts, change opt-outs and fake delivery reports.
	want := ps.AfricasTalkingCli.CallbackToken(ctx, ps.CallbackToken, routeID)
	if want == "" {
		ps.writeError(ctx, rw, apperrors.ErrMissingRequiredData.Extend("callback token is not configured"), http.StatusServiceUnavailable)
		return
	}
	if subtle.ConstantTimeCompare([]byte(req.URL.Query().Get("token")), []byte(want)) != 1 {
		ps.writeError(ctx, rw, apperrors.ErrMissingRequiredData.Extend("invalid callback token"), http.StatusUnauthorized)
		return
	}

	var payload map[string]any
	err := json.NewDecoder(req.Body).Decode(&payload)
	if err != nil {
		ps.writeError(ctx, rw, err, http.StatusBadRequest)
		return
	}

	rawIPData := util.GetIP(req)

	notificationCategory := ps.AfricasTalkingCli.Categorise(ctx, payload)

	var appErr *apperrors.Error
	switch notificationCategory {
	case client.DeliveryReport:
		appErr = ps.handleDeliveryReport(ctx, routeID, rawIPData, payload)

	case client.BulkSMSOptOut:
		appErr = ps.handleBulkSMSOptOut(ctx, routeID, rawIPData, payload)
	case client.SubscriptionNotifications:
		appErr = ps.handleSubscriptionNotifications(ctx, routeID, rawIPData, payload)
	case client.IncomingMessages:
		appErr = ps.handleIncomingMessages(ctx, rawIPData, routeID, payload)
	default:
		appErr = apperrors.ErrInvalidFormat.Extend("Could not determine notification category")
	}

	if appErr != nil {
		ps.writeError(ctx, rw, appErr, appErr.ErrorCode())
		return
	}

	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(rw).Encode("successfully handled")
}

// handleDeliveryReport Sent whenever the mobile service provider confirms or rejects delivery of a message.
//	To receive delivery reports, you need to set a delivery report callback URL. From the dashboard select SMS -> SMS Callback URLs -> Delivery Reports.
//
// Delivery Report notification contents
//
// Parameter
// id String
// A unique identifier for each message. This is the same id as the one in the response when a message is sent.
//
// status String
// The status of the message. Possible values are:
//
// phoneNumber String
// This is phone number that the message was sent out to.
//
// networkCode String
// A unique identifier for the telco that handled the message.
//
// failureReason String Optional
// Only provided if status is Rejected or Failed. Possible values are:
//
// retryCount Integer
// Number of times the request to send a message to the device was retried before it succeeded or definitely failed. Note: This only applies for premium SMS messages.
//

func (ps *ATServer) handleDeliveryReport(ctx context.Context, routeID, ip string, payload map[string]any) *apperrors.Error {

	externalID := utility.PayloadString(payload, "id")
	if externalID == "" {
		return apperrors.ErrMissingRequiredData.Extend("delivery report has no message id")
	}

	internalStatus := commonv1.STATUS_UNKNOWN
	internalState := commonv1.STATE_ACTIVE
	switch utility.PayloadString(payload, "status") {
	case "Success":
		internalStatus = commonv1.STATUS_SUCCESSFUL
		internalState = commonv1.STATE_INACTIVE
	case "Submitted", "Buffered", "AbsentSubscriber", "Sent":
		internalStatus = commonv1.STATUS_QUEUED
	case "Expired", "Failed", "Rejected":
		internalStatus = commonv1.STATUS_FAILED
		internalState = commonv1.STATE_INACTIVE
	}

	extraData := utility.PayloadStrings(payload)
	delete(extraData, "phoneNumber") // status extras are stored; the number is not
	extraData["route"] = routeID
	extraData["ip"] = ip
	if networkCode, ok := utility.PayloadInt(payload, "networkCode"); ok {
		if network, known := client.SupportedNetworksMap[networkCode]; known {
			extraData["network"] = network
		}
	}
	if failureReason := utility.PayloadString(payload, "failureReason"); failureReason != "" {
		if detail, known := client.FailureReasonOnRejectedOrFailedMap[failureReason]; known {
			extraData["failureReasonDetail"] = detail
		}
	}

	extra, err := structpb.NewStruct(extraData)
	if err != nil {
		return apperrors.ErrInvalidFormat.Extend(err.Error())
	}

	// The notification service resolves the notification through the external id the
	// send step recorded, so no internal id is needed here.
	_, err = ps.NotificationCli.StatusUpdate(ctx, &commonv1.StatusUpdateRequest{
		State:      internalState,
		Status:     internalStatus,
		ExternalId: externalID,
		Extras:     extra,
	})
	if err != nil {
		if connect.CodeOf(err) == connect.CodeNotFound {
			util.Log(ctx).WithField("external_id", externalID).Warn("delivery report for unknown message, ignoring")
			return nil
		}
		return apperrors.ErrSystemFailure.Extend(err.Error())
	}
	return nil
}

// handleBulkSMSOptOut Sent whenever a user opts out of receiving messages from your alphanumeric sender ID.
//
// To receive bulk sms opt out notifications, you need to set a bulk sms opt out callback URL. From the dashboard select SMS -> SMS Callback URLs -> Bulk SMS Opt Out.
//
// The instructions on how to opt out are automatically appended to the first message you send to the mobile subscriber. From then onwards, any other message will be sent ‘as is’ to the subscriber.
//
// Bulk sms opt out notification contents
//
// Parameter
// senderId String
// This is the shortcode/alphanumeric sender id the user opted out from.
//
// phoneNumber String
// This will contain the phone number of the subscriber who opted out.
//

func (ps *ATServer) handleBulkSMSOptOut(ctx context.Context, routeID, ip string, payload map[string]any) *apperrors.Error {

	return nil
}

// handleSubscriptionNotifications Sent whenever someone subscribes or unsubscribes from any of your premium SMS products.
//
// To receive premium sms subscription notifications, you need to set a subscription notification callback URL. From the dashboard select SMS -> SMS Callback URLs -> Subscription Notifications.
//
// # Subscription notification contents
//
// Parameter
// phoneNumber String
// Phone number to subscribe or unsubscribe.
//
// shortCode String
// The short code that has this product.
//
// keyword String
// The keyword of the product that the user has subscribed or unsubscribed from.
//
// updateType String
// The type of the update. The value could either be addition or deletion.
func (ps *ATServer) handleSubscriptionNotifications(ctx context.Context, routeID, ip string, payload map[string]any) *apperrors.Error {

	return nil
}

// handleIncomingMessages Sent whenever a message is sent to any of your registered shortcodes.
// To receive incoming messages, you need to set an incoming messages callback URL. From the dashboard select SMS -> SMS Callback URLs -> Incoming Messages.
//
// # Incoming message notification contents
//
// Parameter
// date String
// The date and time when the message was received.
//
// from String
// The number that sent the message.
//
// id String
// The internal ID that we use to store this message.
//
// linkId String Optional
// Parameter required when responding to an on-demand user request with a premium message.
//
// text String
// The message content.
//
// to String
// The number to which the message was sent.
//
// cost String:
// Amount incurred to send this sms. The format of this string is: (3-digit Currency Code)(space)(Decimal Value) e.g KES 1.00
//
// networkCode String
// A unique identifier for the telco that handled the message.
func (ps *ATServer) handleIncomingMessages(ctx context.Context, ip, routeID string, payload map[string]any) *apperrors.Error {

	from := utility.PayloadString(payload, "from")
	text := utility.PayloadString(payload, "text")
	if from == "" {
		return apperrors.ErrMissingRequiredData.Extend("incoming message has no sender")
	}

	log := util.Log(ctx).WithField("route_id", routeID)

	// The sender travels as a profile contact; the number never leaves this service.
	sender, err := ps.Senders.ResolveForRoute(ctx, routeID, from)
	if err != nil {
		if utility.IsTransient(err) {
			// A non-2xx answer makes Africa's Talking redeliver; the inbound id is
			// derived from the provider id, so a redelivery is stored once.
			log.WithError(err).Warn("could not resolve SMS sender, asking for redelivery")
			return apperrors.ErrSystemFailure.Extend("sender could not be resolved")
		}
		log.WithError(err).Error("SMS sender is not a usable contact, dropping message")
		return apperrors.ErrInvalidFormat.Extend("sender is not a valid contact")
	}

	extraData := utility.PayloadStrings(payload)
	// Neither the sender's number nor the text is copied into extras.
	delete(extraData, "from")
	delete(extraData, "text")
	extraData["route"] = routeID
	extraData["ip"] = ip
	extra, err := structpb.NewStruct(extraData)
	if err != nil {
		return apperrors.ErrInvalidFormat.Extend(err.Error())
	}

	notificationPayload, err := structpb.NewStruct(map[string]any{
		"provider_message_id": utility.PayloadString(payload, "id"),
		"date":                utility.PayloadString(payload, "date"),
		"link_id":             utility.PayloadString(payload, "linkId"),
		"to":                  utility.PayloadString(payload, "to"),
	})
	if err != nil {
		return apperrors.ErrInvalidFormat.Extend(err.Error())
	}

	notification := &notificationv1.Notification{
		Id:      inboundNotificationID(utility.PayloadString(payload, "id")),
		Source:  sender.ContactLink(),
		Type:    channelSMS,
		Data:    text,
		RouteId: routeID,
		Extras:  extra,
		Payload: notificationPayload,
	}

	if err = utility.ForwardInbound(ctx, ps.NotificationCli, notification); err != nil {
		if utility.IsTransient(err) {
			log.WithError(err).Warn("could not forward incoming SMS, asking for redelivery")
			return apperrors.ErrSystemFailure.Extend("notification service unavailable")
		}
		log.WithError(err).Error("notification service rejected incoming SMS")
		return apperrors.ErrSystemFailure.Extend(err.Error())
	}

	log.WithFields(map[string]any{
		"contact_id":     sender.ContactID,
		"linked_profile": sender.ProfileID != "",
		"length":         len(text),
	}).Info("incoming SMS forwarded to notification service")
	return nil
}

// channelSMS is the notification type incoming SMS are recorded under.
const channelSMS = "sms"

// inboundNotificationID derives a stable notification id from the provider message id so a
// redelivered webhook is deduplicated by the notification service instead of stored twice.
func inboundNotificationID(providerMessageID string) string {
	if providerMessageID == "" {
		return ""
	}
	return utility.DeterministicID("at", providerMessageID)
}
