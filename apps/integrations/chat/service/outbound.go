package service

import (
	"context"
	"errors"
	"fmt"
	"slices"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"buf.build/gen/go/stawi/chat/connectrpc/go/v2/chat/v1/chatv1connect"
	chatv1 "buf.build/gen/go/stawi/chat/protocolbuffers/go/chat/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/queue"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

// Outbound posts notifications on the chat route into the recipient's bot room.
type Outbound struct {
	rooms   *RoomResolver
	chat    chatv1connect.ChatServiceClient
	notify  notificationv1connect.NotificationServiceClient
	secret  []byte // keys the chat event ids of replies
	txRoute string // the one route this worker serves
}

// NewOutbound returns the subscriber worker for the chat route's queue.
func NewOutbound(
	rooms *RoomResolver,
	chat chatv1connect.ChatServiceClient,
	notify notificationv1connect.NotificationServiceClient,
	eventIDSecret []byte,
	txRouteID string,
) *Outbound {
	return &Outbound{rooms: rooms, chat: chat, notify: notify, secret: eventIDSecret, txRoute: txRouteID}
}

var _ queue.SubscribeWorker = (*Outbound)(nil)

// Handle delivers one notification. A refusal that retrying cannot cure (no such person,
// no recipient, text chat will not take) is reported failed and acknowledged; anything
// else is reported as still active and returned so the queue redelivers, which the
// deterministic event id makes safe.
func (o *Outbound) Handle(ctx context.Context, _ map[string]string, payload []byte) error {
	log := util.Log(ctx).WithField("type", "chat.message.send")
	defer log.Release()

	notification := &notificationv1.Notification{}
	if err := proto.Unmarshal(payload, notification); err != nil {
		log.WithError(err).Error("failed to unmarshal notification, dropping")
		return nil
	}
	log = log.WithField("notification_id", notification.GetId())

	// This queue belongs to one route: anything else on it is a misconfiguration, never posted.
	if notification.GetRouteId() != o.txRoute {
		log.WithField("route_id", notification.GetRouteId()).WithField("expected_route_id", o.txRoute).
			Error("notification is not on this worker's route, refusing to post it")
		return nil
	}

	profileID := notification.GetRecipient().GetProfileId()
	if profileID == "" {
		o.reportFailed(ctx, notification.GetId(), errors.New("recipient has no profile id"))
		return nil
	}

	isPermanent, err := o.deliver(ctx, notification, profileID)
	if err == nil {
		o.report(ctx, &commonv1.StatusUpdateRequest{
			Id: notification.GetId(), State: commonv1.STATE_ACTIVE, Status: commonv1.STATUS_SUCCESSFUL,
			Extras: extras(map[string]any{"channel": "chat"}),
		})
		return nil
	}

	if isPermanent {
		o.reportFailed(ctx, notification.GetId(), err)
		log.WithError(err).Warn("chat delivery failed permanently")
		return nil
	}
	o.report(ctx, &commonv1.StatusUpdateRequest{
		Id: notification.GetId(), State: commonv1.STATE_ACTIVE, Status: commonv1.STATUS_UNKNOWN,
		Extras: extras(map[string]any{"channel": "chat", "error": err.Error()}),
	})
	log.WithError(err).Warn("chat delivery failed, will be retried")
	return err
}

// deliver posts the notification and reports whether a failure is permanent.
func (o *Outbound) deliver(ctx context.Context, n *notificationv1.Notification, profileID string) (bool, error) {
	roomID, err := o.rooms.Resolve(ctx, profileID)
	if err != nil {
		return resolveRefused(ctx, err), err
	}

	err = o.send(ctx, roomID, n)
	if staleRoom(err) {
		// Chat answers a room that is gone as not found, or as permission denied in the
		// event's ack. Ask for the room once more and resend under the same event id.
		o.rooms.Evict(profileID)
		if roomID, err = o.rooms.Resolve(ctx, profileID); err != nil {
			return resolveRefused(ctx, err), err
		}
		err = o.send(ctx, roomID, n)
	}
	if err != nil {
		permanent := sendRefused(ctx, err)
		var ack *ackError
		if !permanent && errors.As(err, &ack) {
			// Chat refused the event itself and it will be retried (it answers "no
			// subscription to room" with Internal): forget the cached room so the next
			// delivery resolves it again instead of retrying a dead room for ever.
			o.rooms.Evict(profileID)
		}
		return permanent, err
	}
	return false, nil
}

// resolveRefused reports whether a failure to resolve the room is final. Chat refusing
// this service's credentials is an operator problem, never the person's, so the
// message waits for the fix instead of being dropped.
func resolveRefused(ctx context.Context, err error) bool {
	switch connect.CodeOf(err) {
	case connect.CodePermissionDenied, connect.CodeUnauthenticated:
		util.Log(ctx).WithError(err).Error("chat refused this service's credentials resolving a bot room")
		return false
	case connect.CodeNotFound, connect.CodeInvalidArgument:
		return true
	default:
		return false
	}
}

// ackError is a refusal chat reported in an event's ack, as opposed to the call failing.
type ackError struct{ err error }

func (e *ackError) Error() string { return "chat refused event: " + e.err.Error() }
func (e *ackError) Unwrap() error { return e.err }

func staleRoom(err error) bool {
	if err == nil {
		return false
	}
	switch connect.CodeOf(err) {
	case connect.CodeNotFound:
		return true
	case connect.CodePermissionDenied:
		var ack *ackError
		return errors.As(err, &ack)
	default:
		return false
	}
}

func (o *Outbound) send(ctx context.Context, roomID string, n *notificationv1.Notification) error {
	eventID, err := EventIDFor(o.secret, n.GetId(), n.GetParentId())
	if err != nil {
		return &ackError{err: connect.NewError(connect.CodeInvalidArgument, err.Error())}
	}
	resp, err := o.chat.SendEvent(ctx, &chatv1.SendEventRequest{Event: []*chatv1.RoomEvent{{
		Id:     eventID,
		RoomId: roomID,
		Type:   chatv1.RoomEventType_ROOM_EVENT_TYPE_MESSAGE,
		Payload: &chatv1.Payload{
			Type: chatv1.PayloadType_PAYLOAD_TYPE_TEXT,
			Data: &chatv1.Payload_Text{Text: &chatv1.TextContent{Body: n.GetData(), Format: "plain"}},
		},
	}}})
	if err != nil {
		return fmt.Errorf("send chat event: %w", err)
	}

	// Chat answers OK and reports each event's outcome in its ack.
	for _, ack := range resp.GetAck() {
		if !slices.Contains(ack.GetEventId(), eventID) {
			continue
		}
		if detail := ack.GetError(); detail != nil {
			return &ackError{err: connect.NewError(connect.Code(uint32(detail.GetCode())), detail.GetMessage())}
		}
		return nil
	}
	return connect.NewError(connect.CodeUnavailable, "chat did not acknowledge the event")
}

// sendRefused reports whether chat's refusal of an event is final: the text or the
// target is wrong (a text over chat's limit is InvalidArgument), not chat unwell. A
// call-level PermissionDenied or Unauthenticated means this service lost its grant, which
// an operator fixes, so it is logged and retried; only an ack-level refusal is final.
func sendRefused(ctx context.Context, err error) bool {
	var ack *ackError
	acked := errors.As(err, &ack)
	switch connect.CodeOf(err) {
	case connect.CodeNotFound, connect.CodeInvalidArgument:
		return true
	case connect.CodePermissionDenied:
		if acked {
			return true
		}
		util.Log(ctx).WithError(err).Error("chat refused this service's credentials sending an event")
		return false
	case connect.CodeUnauthenticated:
		util.Log(ctx).WithError(err).Error("chat did not authenticate this service sending an event")
		return false
	default:
		return false
	}
}

func (o *Outbound) reportFailed(ctx context.Context, id string, cause error) {
	o.report(ctx, &commonv1.StatusUpdateRequest{
		Id: id, State: commonv1.STATE_INACTIVE, Status: commonv1.STATUS_FAILED,
		Extras: extras(map[string]any{"channel": "chat", "error": cause.Error()}),
	})
}

func (o *Outbound) report(ctx context.Context, req *commonv1.StatusUpdateRequest) {
	if _, err := o.notify.StatusUpdate(ctx, req); err != nil {
		util.Log(ctx).WithError(err).WithField("notification_id", req.GetId()).Warn("could not report status")
	}
}

func extras(values map[string]any) *structpb.Struct {
	s, _ := structpb.NewStruct(values)
	return s
}
