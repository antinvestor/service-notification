package queues

import (
	"context"
	"strings"
	"sync"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/apps/integrations/emailsmtp/config"
	"github.com/antinvestor/service-notification/apps/integrations/emailsmtp/service/client"
	"github.com/antinvestor/service-notification/apps/integrations/emailsmtp/service/smtptest"
	"github.com/antinvestor/service-notification/pkg/attachment"
	"github.com/antinvestor/service-notification/pkg/constants"
	"github.com/antinvestor/service-notification/pkg/events"
	frameEvents "github.com/pitabwire/frame/v3/events"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

const interviewICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Stawi//ATS//EN\r\nMETHOD:REQUEST\r\n" +
	"BEGIN:VEVENT\r\nUID:iv1@stawi-ats\r\nDTSTAMP:20261129T080000Z\r\nDTSTART:20261201T090000Z\r\n" +
	"DTEND:20261201T093000Z\r\nSUMMARY:Interview\r\nORGANIZER:mailto:noreply@stawi.local\r\n" +
	"END:VEVENT\r\nEND:VCALENDAR\r\n"

// statusRecorder captures the status updates the handler emits.
type statusRecorder struct {
	frameEvents.Manager
	mu       sync.Mutex
	statuses []*commonv1.StatusUpdateRequest
}

func (r *statusRecorder) Emit(_ context.Context, name string, payload any) error {
	if name != events.NotificationStatusUpdateEvent {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statuses = append(r.statuses, payload.(*commonv1.StatusUpdateRequest))
	return nil
}

func (r *statusRecorder) last(t *testing.T) *commonv1.StatusUpdateRequest {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	require.NotEmpty(t, r.statuses)
	return r.statuses[len(r.statuses)-1]
}

func queuedNotification(t *testing.T, ics string) []byte {
	t.Helper()
	return queuedNotificationFrom(t, ics, true)
}

// queuedNotificationFrom is a notification as the notification service queues it; trusted
// is whether it accepted the calendar from the caller.
func queuedNotificationFrom(t *testing.T, ics string, trusted bool) []byte {
	t.Helper()
	payload, err := structpb.NewStruct(map[string]any{"ics": ics, "job_title": "Go Engineer"})
	require.NoError(t, err)
	extra := map[string]any{"subject": "Interview", "text": "Booked", "html": "<p>Booked</p>"}
	if trusted {
		extra[attachment.ExtraKeyTrusted] = "true"
	}
	extras, err := structpb.NewStruct(extra)
	require.NoError(t, err)
	raw, err := proto.Marshal(&notificationv1.Notification{
		Id:        "n-queue",
		Source:    &commonv1.ContactLink{Detail: "support@stawi.org"},
		Recipient: &commonv1.ContactLink{Detail: "jane@example.com"},
		Payload:   payload,
		Extras:    extras,
	})
	require.NoError(t, err)
	return raw
}

func newHandler(t *testing.T) (*smtptest.Server, *statusRecorder, *messageToSend) {
	t.Helper()
	srv, pool, port := smtptest.Start(t, true)
	cl, err := client.NewClient(nil, &config.EmailSMTPConfig{
		SMTPServerHOST: "localhost", SMTPServerPORT: port, SMTPServerTLSMode: "implicit",
		SMTPServerAccessKey: "k", SMTPServerSecretKey: "s",
	}, nil, nil, client.WithRootCAs(pool))
	require.NoError(t, err)
	rec := &statusRecorder{}
	return srv, rec, NewMessageToSend(rec, nil, nil, cl).(*messageToSend)
}

// TestHandleSendsQueuedInvite takes a notification as the notification service queues
// it (binary proto, the ATS's "ics" template variable in the payload) to the SMTP wire.
func TestHandleSendsQueuedInvite(t *testing.T) {
	srv, rec, handler := newHandler(t)

	err := handler.Handle(t.Context(), map[string]string{constants.PartitionIDHeaderName: "p1"}, queuedNotification(t, interviewICS))
	require.NoError(t, err)

	require.Equal(t, commonv1.STATUS_SUCCESSFUL, rec.last(t).GetStatus())
	_, messages := srv.Snapshot()
	require.Len(t, messages, 1)
	raw := messages[0]
	require.Contains(t, raw, "Content-Type: text/calendar; method=REQUEST; charset=UTF-8")
	require.Contains(t, raw, `Content-Type: application/ics; name="invite.ics"`)
	require.Contains(t, raw, `Content-Disposition: attachment; filename="invite.ics"`)
}

// A calendar from a caller the notification service did not trust is not attached.
func TestHandleIgnoresUntrustedCalendar(t *testing.T) {
	srv, rec, handler := newHandler(t)

	err := handler.Handle(t.Context(), map[string]string{constants.PartitionIDHeaderName: "p1"}, queuedNotificationFrom(t, interviewICS, false))
	require.NoError(t, err)

	require.Equal(t, commonv1.STATUS_SUCCESSFUL, rec.last(t).GetStatus())
	_, messages := srv.Snapshot()
	require.Len(t, messages, 1)
	require.NotContains(t, messages[0], "text/calendar")
	require.NotContains(t, messages[0], "invite.ics")
}

// A calendar too large to attach is dropped: the email still goes out, as it did before
// attachments were supported.
func TestHandleSendsEmailWithoutOversizedInvite(t *testing.T) {
	srv, rec, handler := newHandler(t)

	huge := interviewICS + strings.Repeat("X", 600*1024)
	err := handler.Handle(t.Context(), map[string]string{constants.PartitionIDHeaderName: "p1"}, queuedNotification(t, huge))
	require.NoError(t, err)

	require.Equal(t, commonv1.STATUS_SUCCESSFUL, rec.last(t).GetStatus())
	_, messages := srv.Snapshot()
	require.Len(t, messages, 1)
	require.NotContains(t, messages[0], "invite.ics")
	require.NotContains(t, messages[0], "text/calendar")
}

// A message the SMTP server refuses for good fails the notification instead of being
// retried forever.
func TestHandleFailsPermanentRejection(t *testing.T) {
	srv, rec, handler := newHandler(t)
	srv.ReplyToData("552 5.3.4 message size exceeds fixed limit")

	err := handler.Handle(t.Context(), map[string]string{constants.PartitionIDHeaderName: "p1"}, queuedNotification(t, interviewICS))
	require.NoError(t, err)

	st := rec.last(t)
	require.Equal(t, commonv1.STATUS_FAILED, st.GetStatus())
	require.Equal(t, commonv1.STATE_INACTIVE, st.GetState())
	require.Contains(t, st.GetExtras().AsMap()["error"], "552")
}
