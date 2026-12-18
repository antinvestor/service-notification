package service

import (
	"context"
	"encoding/json"
	"fmt"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	chatv1 "buf.build/gen/go/stawi/chat/protocolbuffers/go/chat/v1"
	"github.com/antinvestor/service-notification/pkg/utility"
	"github.com/pitabwire/frame/v3/queue"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	channelChat      = "chat"
	payloadTypeText  = "PAYLOAD_TYPE_TEXT"
	roomEventMessage = "ROOM_EVENT_TYPE_MESSAGE"
)

// roomEventFact is the part of chat's RoomEventPublishedFact this service reads.
type roomEventFact struct {
	EventID          string          `json:"event_id"`
	RoomID           string          `json:"room_id"`
	ProfileID        string          `json:"profile_id"`
	RoomEventType    string          `json:"room_event_type"`
	PayloadType      string          `json:"payload_type"`
	Payload          json.RawMessage `json:"payload"`
	PayloadTruncated bool            `json:"payload_truncated"`
}

// Inbound turns what a person writes in their bot room into inbound notifications.
type Inbound struct {
	notify    notificationv1connect.NotificationServiceClient
	rxRouteID string
}

// NewInbound returns the subscriber worker for the bot-room subject; every message it
// forwards is received on rxRouteID.
func NewInbound(notify notificationv1connect.NotificationServiceClient, rxRouteID string) *Inbound {
	return &Inbound{notify: notify, rxRouteID: rxRouteID}
}

var _ queue.SubscribeWorker = (*Inbound)(nil)

// Handle forwards one fact. Facts that are not a person's text message are
// acknowledged and ignored; a failed forward is returned so the queue redelivers (the
// notification id is a valid xid derived from the chat event id, which the notification
// service deduplicates on, so a replay is the same message).
func (i *Inbound) Handle(ctx context.Context, _ map[string]string, payload []byte) error {
	log := util.Log(ctx).WithField("type", "chat.message.receive")
	defer log.Release()

	var fact roomEventFact
	if err := json.Unmarshal(payload, &fact); err != nil {
		// Never the error itself: it can quote the payload, which holds a person's text.
		log.WithField("error_type", fmt.Sprintf("%T", err)).Error("failed to decode room event fact, dropping")
		return nil
	}
	log = log.WithField("event_id", fact.EventID)

	if fact.PayloadTruncated {
		log.WithField("room_id", fact.RoomID).Warn("dropping a truncated room event; its text is not in the fact")
		return nil
	}
	if fact.RoomEventType != roomEventMessage || fact.PayloadType != payloadTypeText ||
		fact.EventID == "" || fact.ProfileID == "" {
		log.WithField("payload_type", fact.PayloadType).Debug("ignoring room event")
		return nil
	}

	var body chatv1.Payload
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(fact.Payload, &body); err != nil {
		log.WithField("error_type", fmt.Sprintf("%T", err)).Error("failed to decode text payload, dropping")
		return nil
	}
	text := body.GetText().GetBody()
	if text == "" {
		return nil
	}

	// The fact's tenancy travels in the message's claims (chat sets them; Frame copies them
	// into the queue headers). Without it the message would be received in the integration's
	// own tenancy, so it is dropped.
	if claims := security.ClaimsFromContext(ctx); claims == nil || claims.GetTenantID() == "" || claims.GetPartitionID() == "" {
		log.Error("room event carries no tenant or partition, dropping the message")
		return nil
	}

	id, err := inboundNotificationID(fact.EventID)
	if err != nil {
		log.WithError(err).Error("chat event id is not an xid, dropping the message")
		return nil
	}
	notification := &notificationv1.Notification{
		Id:      id,
		Source:  &commonv1.ContactLink{ProfileId: fact.ProfileID},
		Type:    channelChat,
		Data:    text,
		RouteId: i.rxRouteID,
	}
	if err := utility.ForwardInbound(ctx, i.notify, notification); err != nil {
		log.WithError(err).Warn("could not forward inbound message, will be retried")
		return err
	}
	return nil
}
