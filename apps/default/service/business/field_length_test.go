package business_test

import (
	"strings"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
)

// Send and inbound queueing reject a notification that cannot fit its columns with
// InvalidArgument, before it reaches the save queue; billing's 16-character type is
// accepted.
func (s *LaneTestSuite) TestQueueRejectsFieldsLongerThanTheirColumns() {
	testCases := []struct {
		name    string
		mutate  func(n *notificationv1.Notification)
		wantErr bool
	}{
		{name: "billing document type", mutate: func(n *notificationv1.Notification) { n.Type = "billing_document" }},
		{name: "type at the column width", mutate: func(n *notificationv1.Notification) {
			n.Type = strings.Repeat("t", models.MaxNotificationType)
		}},
		{name: "type over the column width", wantErr: true, mutate: func(n *notificationv1.Notification) {
			n.Type = strings.Repeat("t", models.MaxNotificationType+1)
		}},
		{name: "recipient contact id over the column width", wantErr: true, mutate: func(n *notificationv1.Notification) {
			n.Recipient = &commonv1.ContactLink{ContactId: strings.Repeat("c", 51)}
		}},
		{name: "id over the column width", wantErr: true, mutate: func(n *notificationv1.Notification) {
			n.Id = strings.Repeat("i", 51)
		}},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res := s.CreateService(t, dep)

		for _, tc := range testCases {
			for _, direction := range []string{"out", "in"} {
				t.Run(tc.name+" "+direction, func(t *testing.T) {
					rec := &laneRecorder{}
					nb := business.NewNotificationBusiness(ctx, nil, rec, nil, nil,
						res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
						res.TemplateDataRepo, res.RouteRepo)

					msg := &notificationv1.Notification{
						Language:  "en",
						Recipient: &commonv1.ContactLink{ContactId: "contact-1"},
						Data:      "Your invoice",
					}
					tc.mutate(msg)

					var err error
					if direction == "out" {
						_, err = nb.QueueOut(ctx, msg)
					} else {
						_, err = nb.QueueIn(ctx, msg)
					}

					if !tc.wantErr {
						require.NoError(t, err)
						require.Len(t, rec.emits, 1, "the save is queued")
						return
					}
					require.Error(t, err)
					require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
					require.ErrorIs(t, err, models.ErrFieldTooLong)
					require.Empty(t, rec.emits, "nothing is queued for a notification that cannot be stored")
				})
			}
		}
	})
}
