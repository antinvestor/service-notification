package service

import (
	"context"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
)

// Real xids, as chat and the notification service mint them.
var (
	base = time.Now().Add(-time.Minute).Truncate(time.Second)
	ev1  = xid.NewWithTime(base).String()
	ev2  = xid.NewWithTime(base.Add(time.Second)).String()
	ev3  = xid.NewWithTime(base.Add(2 * time.Second)).String()
	nid1 = xid.NewWithTime(base.Add(time.Second)).String()
	nid2 = xid.NewWithTime(base.Add(time.Second)).String() // same second, later counter
)

func mustEventID(t *testing.T, notificationID, parentID string) string {
	t.Helper()
	id, err := eventIDFor(notificationID, parentID)
	require.NoError(t, err)
	return id
}

func mustInboundID(t *testing.T, eventID string) string {
	t.Helper()
	id, err := inboundNotificationID(eventID)
	require.NoError(t, err)
	return id
}

func timeOf(t *testing.T, id string) time.Time {
	t.Helper()
	parsed, err := xid.FromString(id)
	require.NoError(t, err, "a valid xid")
	return parsed.Time()
}

// An inbound id carries the time of the chat message (it orders and deduplicates;
// retention does not read it).
func TestInboundIDKeepsTheMessageTime(t *testing.T) {
	t.Parallel()
	id := mustInboundID(t, ev1)
	require.Equal(t, timeOf(t, ev1), timeOf(t, id))
	require.Equal(t, id, mustInboundID(t, ev1), "redelivery gives the same id")
	require.NotEqual(t, id, mustInboundID(t, ev2))
	require.NotEqual(t, ev1, id, "not the chat event id itself")
}

func TestInboundIDRejectsAnInvalidEventID(t *testing.T) {
	t.Parallel()
	_, err := inboundNotificationID("not-an-xid")
	require.Error(t, err)
}

// Chat orders and pages a room by event id: a reply sent later (a later second) sorts
// later, and a reply sorts after the message it answers even in the same second. Two
// replies inside one second may be in either order (accepted: one message per person at
// a time).
func TestReplyEventIDsFollowTheMessageAnswered(t *testing.T) {
	t.Parallel()
	first := mustEventID(t, nid1, "")
	later := mustEventID(t, xid.NewWithTime(base.Add(5*time.Second)).String(), "")
	require.Less(t, first, later, "a reply made seconds later sorts later")
	require.Equal(t, first, mustEventID(t, nid1, ""), "redelivery gives the same id")
	require.Equal(t, timeOf(t, nid1), timeOf(t, first), "the id keeps the notification's time")

	messageID := xid.NewWithTime(timeOf(t, nid1)).String()
	inbound := mustInboundID(t, messageID)
	reply := mustEventID(t, nid1, inbound)
	require.Greater(t, reply, messageID)
	require.Greater(t, mustEventID(t, nid2, inbound), messageID)

	late := xid.NewWithTime(base.Add(time.Hour)).String()
	require.Equal(t, timeOf(t, late), timeOf(t, mustEventID(t, late, inbound)))

	require.Equal(t, first, mustEventID(t, nid1, "not-an-xid"))
}

// The notification id is visible to people and partly predictable, and chat's duplicate
// check is global: the chat event id must not be it, nor share its tail.
func TestEventIDNeverExposesTheNotificationID(t *testing.T) {
	t.Parallel()
	for _, parent := range []string{"", mustInboundID(t, ev1)} {
		id := mustEventID(t, nid1, parent)
		require.NotEqual(t, nid1, id)
		src, err := xid.FromString(nid1)
		require.NoError(t, err)
		got, err := xid.FromString(id)
		require.NoError(t, err)
		require.NotEqual(t, src[4:], got[4:], "the machine, pid and counter bytes are hashed")
	}
	require.NotEqual(t, mustEventID(t, nid1, ""), mustEventID(t, nid2, ""))
}

func TestOutboundWithAnInvalidNotificationIDIsFailed(t *testing.T) {
	t.Parallel()
	chat, notif := newFakeChat(), &fakeNotification{}
	out := newOutbound(t, chat, notif)
	raw, err := proto.Marshal(&notificationv1.Notification{Id: "n1", Recipient: &commonv1.ContactLink{ProfileId: "p1"}, Data: "hi"})
	require.NoError(t, err)

	require.NoError(t, out.Handle(context.Background(), nil, raw))
	_, events := chat.snapshot()
	require.Empty(t, events)
	statuses, _ := notif.snapshot()
	require.Len(t, statuses, 1)
	require.Equal(t, commonv1.STATUS_FAILED, statuses[0].GetStatus())
}

// An inbound message dated anywhere keeps its id deterministic and valid, and a reply to
// a message dated at the largest time does not wrap to 1970.
func TestIDsSurviveExtremeDatesAndDoNotWrap(t *testing.T) {
	t.Parallel()
	for _, at := range []time.Time{time.Unix(365*24*3600, 0), time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)} {
		event := xid.NewWithTime(at).String()
		id := mustInboundID(t, event)
		require.Equal(t, id, mustInboundID(t, event), "redelivery gives the same id")
		require.Equal(t, timeOf(t, event), timeOf(t, id))
	}

	var maxed xid.ID
	maxed[0], maxed[1], maxed[2], maxed[3] = 0xff, 0xff, 0xff, 0xff
	parent := mustInboundID(t, maxed.String())
	reply := mustEventID(t, nid1, parent)
	require.GreaterOrEqual(t, reply[:6], parent[:6], "no wrap to an earlier time")
	require.Equal(t, timeOf(t, parent), timeOf(t, reply))
}
