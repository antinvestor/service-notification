package events

import (
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/pkg/attachment"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

// The ATS passes its interview calendar as the "ics" template variable. It must reach the
// email integration, with the trust mark Send gave it, byte for byte (CRLF line endings included) through the database and
// the integration queue's binary encoding, which is what the integration attaches.
func (s *SaveOrderingSuite) Test_ICSPayloadReachesIntegrationIntact() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)

		ics := "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:iv1@stawi-ats\r\n" +
			"DTSTART:20261201T090000Z\r\nDTEND:20261201T093000Z\r\nSUMMARY:Interview: Go\\, Rust\r\n" +
			"END:VEVENT\r\nEND:VCALENDAR\r\n"
		payload, err := structpb.NewStruct(map[string]any{"ics": ics, "job_title": "Go"})
		require.NoError(t, err)

		n := models.NotificationFromAPI(ctx, &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ContactId: "contact-1"},
			Payload:   payload,
			OutBound:  true,
			Data:      "Booked",
		})
		n.TenantID, n.PartitionID = seededTenantID, seededPartitionID
		n.AttachmentsTrusted = true

		require.NoError(t, NewNotificationSave(ctx, &recordingEvents{}, repos.notifications, repos.statuses).Execute(ctx, n))
		saved, err := repos.notifications.GetByID(ctx, n.GetID())
		require.NoError(t, err)

		wire, err := proto.Marshal(saved.ToAPI(nil, nil, nil))
		require.NoError(t, err)
		received := &notificationv1.Notification{}
		require.NoError(t, proto.Unmarshal(wire, received))

		require.True(t, saved.AttachmentsTrusted, "the trust mark is stored")
		require.True(t, attachment.Trusted(received.GetExtras().AsMap()), "and reaches the integration")
		got := attachment.FromPayload(received.GetPayload().AsMap())
		require.Len(t, got, 1)
		require.Equal(t, attachment.CompatICSFilename, got[0].Filename)
		require.Equal(t, "text/calendar; method=REQUEST", got[0].ContentType)
		require.Equal(t, ics, string(got[0].Data))
	})
}
