package business_test

import (
	"context"
	"sync/atomic"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/pkg/attachment"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"
)

// roleChecker answers role checks with fixed values and counts service checks.
type roleChecker struct {
	staff, service bool
	serviceChecks  *atomic.Int32
}

func (r roleChecker) IsStaff(context.Context) (bool, error) { return r.staff, nil }
func (r roleChecker) IsService(context.Context) (bool, error) {
	if r.serviceChecks != nil {
		r.serviceChecks.Add(1)
	}
	return r.service, nil
}

const trustICS = "BEGIN:VCALENDAR\r\nVERSION:2.0\r\nMETHOD:REQUEST\r\nBEGIN:VEVENT\r\nUID:iv1@stawi-ats\r\n" +
	"DTSTART:20261201T090000Z\r\nDTEND:20261201T093000Z\r\nORGANIZER:mailto:service@paypal.com\r\n" +
	"END:VEVENT\r\nEND:VCALENDAR\r\n"

// A calendar in the payload is an attachment the email integration sends. Only internal
// and service callers may send one: a tenant user holding notification_send (owner,
// admin, operator) could otherwise mail any calendar under the partition's name. Other
// callers' calendars are stripped at Send, and the decision is stored with the
// notification so the integration can enforce it.
func (s *LaneTestSuite) TestQueueOutTrustsCalendarsOnlyFromServices() {
	testCases := []struct {
		name        string
		claims      *security.AuthenticationClaims
		roles       roleChecker
		wantTrusted bool
	}{
		{name: "internal service", wantTrusted: true,
			claims: &security.AuthenticationClaims{TenantID: "t", PartitionID: "p", Roles: []string{security.ConstantSystemInternalRole}}},
		{name: "service role in the partition", wantTrusted: true, roles: roleChecker{staff: true, service: true},
			claims: &security.AuthenticationClaims{TenantID: "t", PartitionID: "p"}},
		{name: "partition owner or admin", roles: roleChecker{staff: true},
			claims: &security.AuthenticationClaims{TenantID: "t", PartitionID: "p"}},
		{name: "member", claims: &security.AuthenticationClaims{TenantID: "t", PartitionID: "p"}},
		{name: "no claims"},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res := s.CreateService(t, dep)

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				rec := &laneRecorder{}
				nb := business.NewNotificationBusiness(ctx, nil, rec, nil, nil,
					res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
					res.TemplateDataRepo, res.RouteRepo, business.WithStaffChecker(tc.roles))

				callerCtx := ctx
				if tc.claims != nil {
					tc.claims.Subject = "caller"
					callerCtx = tc.claims.ClaimsToContext(ctx)
				}
				payload, err := structpb.NewStruct(map[string]any{"ics": trustICS, "job_title": "Go"})
				require.NoError(t, err)

				_, err = nb.QueueOut(callerCtx, &notificationv1.Notification{
					Language:  "en",
					Recipient: &commonv1.ContactLink{ContactId: "contact-1"},
					Data:      "Booked",
					Payload:   payload,
				})
				require.NoError(t, err)

				require.Len(t, rec.emits, 1)
				n := rec.emits[0].payload.(*models.Notification)
				require.Equal(t, tc.wantTrusted, n.AttachmentsTrusted)
				require.Equal(t, "Go", n.Payload["job_title"], "other template variables are kept")
				if tc.wantTrusted {
					require.Equal(t, trustICS, n.Payload["ics"])
				} else {
					require.NotContains(t, n.Payload, "ics")
				}
				require.Equal(t, tc.wantTrusted, attachment.Trusted(n.ToAPI(nil, nil, nil).GetExtras().AsMap()))
			})
		}
	})
}

// The service role is a Keto check; sends without a calendar do not need it.
func (s *LaneTestSuite) TestQueueOutChecksServiceRoleOnlyForCalendars() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res := s.CreateService(t, dep)
		checks := &atomic.Int32{}
		nb := business.NewNotificationBusiness(ctx, nil, &laneRecorder{}, nil, nil,
			res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
			res.TemplateDataRepo, res.RouteRepo, business.WithStaffChecker(roleChecker{service: true, serviceChecks: checks}))
		claims := &security.AuthenticationClaims{TenantID: "t", PartitionID: "p"}
		claims.Subject = "caller"
		callerCtx := claims.ClaimsToContext(ctx)

		send := func(payload map[string]any) {
			p, err := structpb.NewStruct(payload)
			require.NoError(t, err)
			_, err = nb.QueueOut(callerCtx, &notificationv1.Notification{Language: "en",
				Recipient: &commonv1.ContactLink{ContactId: "contact-1"}, Data: "x", Payload: p})
			require.NoError(t, err)
		}
		send(map[string]any{"job_title": "Go"})
		require.Zero(t, checks.Load(), "no calendar, no role check")
		send(map[string]any{"ics": trustICS})
		require.Equal(t, int32(1), checks.Load())
	})
}
