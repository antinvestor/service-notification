package service

import (
	"context"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	chatv1 "buf.build/gen/go/stawi/chat/protocolbuffers/go/chat/v1"
	"connectrpc.com/connect/v2"
	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

const roomName = "Overdo"

func newOutbound(t *testing.T, chat *fakeChat, notif *fakeNotification) *Outbound {
	t.Helper()
	cli := chat.client(t)
	return NewOutbound(NewRoomResolver(cli, roomName, 100), cli, notif.client(t))
}

func payloadOf(t *testing.T, id, profileID, text string) []byte {
	t.Helper()
	raw, err := proto.Marshal(&notificationv1.Notification{
		Id:        id,
		Recipient: &commonv1.ContactLink{ProfileId: profileID},
		Data:      text,
	})
	require.NoError(t, err)
	return raw
}

func TestSendsTextToResolvedRoom(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	out := newOutbound(t, chat, notif)

	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "time to plan")))

	rooms, events := chat.snapshot()
	require.Len(t, rooms, 1)
	require.Equal(t, chatv1.RoomType_ROOM_TYPE_BOT, rooms[0].GetType())
	require.Equal(t, roomName, rooms[0].GetName())
	require.Equal(t, "p1", rooms[0].GetMembers()[0].GetProfileId())

	require.Len(t, events, 1)
	ev := events[0]
	require.Equal(t, "room-p1", ev.GetRoomId())
	require.Equal(t, chatv1.RoomEventType_ROOM_EVENT_TYPE_MESSAGE, ev.GetType())
	require.Equal(t, chatv1.PayloadType_PAYLOAD_TYPE_TEXT, ev.GetPayload().GetType())
	require.Equal(t, "time to plan", ev.GetPayload().GetText().GetBody())
	require.Equal(t, xidFrom("n1"), ev.GetId())

	statuses, _ := notif.snapshot()
	require.Len(t, statuses, 1)
	require.Equal(t, "n1", statuses[0].GetId())
	require.Equal(t, commonv1.STATUS_SUCCESSFUL, statuses[0].GetStatus())
}

func TestXidFromIsDeterministicXid(t *testing.T) {
	t.Parallel()
	a, b, c := xidFrom("n1"), xidFrom("n1"), xidFrom("n2")
	require.Equal(t, a, b)
	require.NotEqual(t, a, c)
	require.Len(t, a, 20)
	_, err := xid.FromString(a)
	require.NoError(t, err)
}

func TestRedeliveredNotificationReusesEventID(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	out := newOutbound(t, chat, notif)

	raw := payloadOf(t, "n1", "p1", "hello")
	require.NoError(t, out.Handle(context.Background(), nil, raw))
	require.NoError(t, out.Handle(context.Background(), nil, raw))

	_, events := chat.snapshot()
	require.Len(t, events, 2)
	require.Equal(t, events[0].GetId(), events[1].GetId())
}

func TestRoomCacheAvoidsSecondResolve(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	out := newOutbound(t, chat, notif)

	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "a")))
	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n2", "p1", "b")))

	rooms, events := chat.snapshot()
	require.Len(t, rooms, 1)
	require.Len(t, events, 2)
}

func TestUnknownProfileIsFailed(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	chat.roomFor = func(string, int) (string, error) {
		return "", connect.NewError(connect.CodeNotFound, "no such profile")
	}
	out := newOutbound(t, chat, notif)

	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "ghost", "hi")),
		"a permanent failure is acknowledged, not redelivered")

	_, events := chat.snapshot()
	require.Empty(t, events)
	statuses, _ := notif.snapshot()
	require.Len(t, statuses, 1)
	require.Equal(t, commonv1.STATUS_FAILED, statuses[0].GetStatus())
	require.Equal(t, commonv1.STATE_INACTIVE, statuses[0].GetState())
}

func TestStaleRoomIsReResolved(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	chat.roomFor = func(profileID string, call int) (string, error) {
		if call == 1 {
			return "old-" + profileID, nil
		}
		return "new-" + profileID, nil
	}
	out := newOutbound(t, chat, notif)
	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "a")))

	chat.mu.Lock()
	chat.sendErrs = []error{connect.NewError(connect.CodeNotFound, "room gone")}
	chat.mu.Unlock()
	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n2", "p1", "b")))

	rooms, events := chat.snapshot()
	require.Len(t, rooms, 2)
	require.Len(t, events, 2)
	require.Equal(t, "new-p1", events[1].GetRoomId())
	statuses, _ := notif.snapshot()
	require.Equal(t, commonv1.STATUS_SUCCESSFUL, statuses[len(statuses)-1].GetStatus())
}

func TestTransientSendErrorIsFailedAndRedelivers(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	chat.sendErrs = []error{connect.NewError(connect.CodeUnavailable, "chat down")}
	out := newOutbound(t, chat, notif)

	err := out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "hi"))
	require.Error(t, err)
	statuses, _ := notif.snapshot()
	require.Len(t, statuses, 1)
	require.Equal(t, commonv1.STATUS_UNKNOWN, statuses[0].GetStatus())
	require.Equal(t, commonv1.STATE_ACTIVE, statuses[0].GetState())

	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "hi")))
	_, events := chat.snapshot()
	require.Len(t, events, 1)
}

func TestNotificationWithoutRecipientIsFailed(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	out := newOutbound(t, chat, notif)

	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "", "hi")))
	statuses, _ := notif.snapshot()
	require.Len(t, statuses, 1)
	require.Equal(t, commonv1.STATUS_FAILED, statuses[0].GetStatus())
}

func setAckErrs(chat *fakeChat, errs ...error) {
	chat.mu.Lock()
	defer chat.mu.Unlock()
	chat.ackErrs = errs
}

func TestAckInternalErrorRedeliversAndIsNotSuccess(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	setAckErrs(chat, connect.NewError(connect.CodeInternal, "boom"))
	out := newOutbound(t, chat, notif)

	require.Error(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "hi")))
	statuses, _ := notif.snapshot()
	require.Len(t, statuses, 1)
	require.Equal(t, commonv1.STATUS_UNKNOWN, statuses[0].GetStatus())
	require.Equal(t, commonv1.STATE_ACTIVE, statuses[0].GetState())
}

func TestAckInvalidArgumentIsFailedAndAcked(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	setAckErrs(chat, connect.NewError(connect.CodeInvalidArgument, "text too long"))
	out := newOutbound(t, chat, notif)

	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "hi")))
	statuses, _ := notif.snapshot()
	require.Len(t, statuses, 1)
	require.Equal(t, commonv1.STATUS_FAILED, statuses[0].GetStatus())
	require.Equal(t, commonv1.STATE_INACTIVE, statuses[0].GetState())
}

func TestMissingAckIsTransient(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	chat.noAck = true
	out := newOutbound(t, chat, notif)

	require.Error(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "hi")))
	statuses, _ := notif.snapshot()
	require.Equal(t, commonv1.STATUS_UNKNOWN, statuses[0].GetStatus())
}

func TestStaleRoomInAckIsReResolved(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	chat.roomFor = func(profileID string, call int) (string, error) {
		if call == 1 {
			return "old-" + profileID, nil
		}
		return "new-" + profileID, nil
	}
	out := newOutbound(t, chat, notif)
	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "a")))

	setAckErrs(chat, connect.NewError(connect.CodePermissionDenied, "no such room"))
	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n2", "p1", "b")))

	rooms, events := chat.snapshot()
	require.Len(t, rooms, 2)
	require.Len(t, events, 2)
	require.Equal(t, "new-p1", events[1].GetRoomId())
	require.Equal(t, xidFrom("n2"), events[1].GetId())
	statuses, _ := notif.snapshot()
	require.Equal(t, commonv1.STATUS_SUCCESSFUL, statuses[len(statuses)-1].GetStatus())
}

func TestRefusedAgainAfterReResolveIsPermanent(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	setAckErrs(chat,
		connect.NewError(connect.CodePermissionDenied, "no"),
		connect.NewError(connect.CodePermissionDenied, "still no"))
	out := newOutbound(t, chat, notif)

	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "hi")))
	statuses, _ := notif.snapshot()
	require.Equal(t, commonv1.STATUS_FAILED, statuses[len(statuses)-1].GetStatus())
}

func TestCreateRoomMisconfigurationIsTransient(t *testing.T) {
	t.Parallel()
	for _, code := range []connect.Code{connect.CodePermissionDenied, connect.CodeUnauthenticated} {
		chat, notif := newFakeChat(), &fakeNotification{}
		chat.roomFor = func(string, int) (string, error) { return "", connect.NewError(code, "service not allowed") }
		out := newOutbound(t, chat, notif)

		require.Error(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "hi")), code.String())
		statuses, _ := notif.snapshot()
		require.Equal(t, commonv1.STATUS_UNKNOWN, statuses[0].GetStatus())
	}
}

func TestCreateRoomInvalidArgumentIsPermanent(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	chat.roomFor = func(string, int) (string, error) {
		return "", connect.NewError(connect.CodeInvalidArgument, "bad profile")
	}
	out := newOutbound(t, chat, notif)

	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "hi")))
	statuses, _ := notif.snapshot()
	require.Equal(t, commonv1.STATUS_FAILED, statuses[0].GetStatus())
}

func TestRPCPermissionDeniedOnSendIsTransient(t *testing.T) {
	t.Parallel()
	for _, code := range []connect.Code{connect.CodePermissionDenied, connect.CodeUnauthenticated} {
		chat, notif := newFakeChat(), &fakeNotification{}
		chat.sendErrs = []error{connect.NewError(code, "grant lost")}
		out := newOutbound(t, chat, notif)

		require.Error(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "hi")), code.String())
		statuses, _ := notif.snapshot()
		require.Len(t, statuses, 1)
		require.Equal(t, commonv1.STATUS_UNKNOWN, statuses[0].GetStatus())
	}
}

func TestSecondResolveNotFoundIsPermanent(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	chat.roomFor = func(profileID string, call int) (string, error) {
		if call == 1 {
			return "old-" + profileID, nil
		}
		return "", connect.NewError(connect.CodeNotFound, "profile gone")
	}
	out := newOutbound(t, chat, notif)
	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n1", "p1", "a")))

	setAckErrs(chat, connect.NewError(connect.CodePermissionDenied, "no such room"))
	require.NoError(t, out.Handle(context.Background(), nil, payloadOf(t, "n2", "p1", "b")))
	statuses, _ := notif.snapshot()
	require.Equal(t, commonv1.STATUS_FAILED, statuses[len(statuses)-1].GetStatus())
}
