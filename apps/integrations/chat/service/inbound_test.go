package service

import (
	"context"
	"encoding/json"
	"testing"

	chatv1 "buf.build/gen/go/stawi/chat/protocolbuffers/go/chat/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/security"
	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
)

const rxRoute = "overdo-in"

func factJSON(t *testing.T, eventID, profileID string, payload *chatv1.Payload) []byte {
	t.Helper()
	raw, err := protojson.Marshal(payload)
	require.NoError(t, err)
	out, err := json.Marshal(map[string]any{
		"event_id":        eventID,
		"room_id":         "room-1",
		"profile_id":      profileID,
		"room_event_type": "ROOM_EVENT_TYPE_MESSAGE",
		"payload_type":    payload.GetType().String(),
		"payload":         json.RawMessage(raw),
	})
	require.NoError(t, err)
	return out
}

func textPayload(body string) *chatv1.Payload {
	return &chatv1.Payload{
		Type: chatv1.PayloadType_PAYLOAD_TYPE_TEXT,
		Data: &chatv1.Payload_Text{Text: &chatv1.TextContent{Body: body}},
	}
}

func TestTextFactBecomesInboundNotification(t *testing.T) {
	t.Parallel()
	notif := &fakeNotification{}
	in := NewInbound(notif.client(t), rxRoute)

	require.NoError(t, in.Handle(withTenancy(), nil, factJSON(t, ev1, "p1", textPayload("done with the report"))))

	_, received := notif.snapshot()
	require.Len(t, received, 1)
	n := received[0]
	require.Equal(t, mustInboundID(t, ev1), n.GetId())
	_, err := xid.FromString(n.GetId())
	require.NoError(t, err, "the notification service deduplicates only valid xids")
	require.Equal(t, "p1", n.GetSource().GetProfileId())
	require.Equal(t, "chat", n.GetType())
	require.Equal(t, "done with the report", n.GetData())
	require.Equal(t, rxRoute, n.GetRouteId())
}

func TestNonTextIsIgnored(t *testing.T) {
	t.Parallel()
	notif := &fakeNotification{}
	in := NewInbound(notif.client(t), rxRoute)

	reaction := &chatv1.Payload{Type: chatv1.PayloadType_PAYLOAD_TYPE_REACTION}
	require.NoError(t, in.Handle(withTenancy(), nil, factJSON(t, ev1, "p1", reaction)))
	require.NoError(t, in.Handle(withTenancy(), nil, []byte("not json")))
	require.NoError(t, in.Handle(withTenancy(), nil, factJSON(t, ev2, "", textPayload("no sender"))))
	require.NoError(t, in.Handle(withTenancy(), nil, factJSON(t, ev3, "p1", textPayload(""))))

	_, received := notif.snapshot()
	require.Empty(t, received)
}

func TestReceiveErrorRedelivers(t *testing.T) {
	t.Parallel()
	notif := &fakeNotification{receiveErr: connect.NewError(connect.CodeUnavailable, "notification down")}
	in := NewInbound(notif.client(t), rxRoute)

	fact := factJSON(t, ev1, "p1", textPayload("hello"))
	require.Error(t, in.Handle(withTenancy(), nil, fact))

	notif.mu.Lock()
	notif.receiveErr = nil
	notif.mu.Unlock()
	require.NoError(t, in.Handle(withTenancy(), nil, fact))

	_, received := notif.snapshot()
	require.Len(t, received, 1)
	require.Equal(t, mustInboundID(t, ev1), received[0].GetId())
}

func TestNonMessageTextFactIsIgnored(t *testing.T) {
	t.Parallel()
	notif := &fakeNotification{}
	in := NewInbound(notif.client(t), rxRoute)

	raw := factJSON(t, ev1, "p1", textPayload("edit"))
	var fact map[string]any
	require.NoError(t, json.Unmarshal(raw, &fact))
	fact["room_event_type"] = "ROOM_EVENT_TYPE_EVENT"
	raw, err := json.Marshal(fact)
	require.NoError(t, err)

	require.NoError(t, in.Handle(withTenancy(), nil, raw))
	_, received := notif.snapshot()
	require.Empty(t, received)
}

// withTenancy is the context a queue message arrives in: chat sets the claims.
func withTenancy() context.Context {
	claims := &security.AuthenticationClaims{TenantID: "tenant-app", PartitionID: "partition-app"}
	return claims.ClaimsToContext(context.Background())
}

// A fact without tenant or partition is dropped, never received in the integration's own.
func TestFactWithoutTenancyIsDropped(t *testing.T) {
	t.Parallel()
	notif := &fakeNotification{}
	in := NewInbound(notif.client(t), rxRoute)
	fact := factJSON(t, ev1, "p1", textPayload("hello"))
	for _, ctx := range []context.Context{
		context.Background(),
		(&security.AuthenticationClaims{TenantID: "tenant-app"}).ClaimsToContext(context.Background()),
		(&security.AuthenticationClaims{PartitionID: "partition-app"}).ClaimsToContext(context.Background()),
	} {
		require.NoError(t, in.Handle(ctx, nil, fact))
	}
	_, received := notif.snapshot()
	require.Empty(t, received)
}
