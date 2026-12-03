package business_test

import (
	"context"
	"sync"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/events"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/tests"
	fevents "github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type LaneTestSuite struct {
	tests.BaseTestSuite
}

func TestLaneTestSuite(t *testing.T) {
	suite.Run(t, new(LaneTestSuite))
}

type laneEmit struct {
	name     string
	priority bool
	payload  any
}

// laneRecorder records which lane each emitted event was sent on.
type laneRecorder struct {
	fevents.Manager
	mu    sync.Mutex
	emits []laneEmit
}

func (r *laneRecorder) Emit(ctx context.Context, name string, payload any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.emits = append(r.emits, laneEmit{name: name, priority: events.IsPriorityLane(ctx), payload: payload})
	return nil
}

// Contact verification codes sent by an internal service go on the priority lane; other
// sends, and the same template sent by anyone else, stay on the shared queue. Either way a send is one save event carrying the notification, and the response
// names the initial status the save handler writes.
func (s *LaneTestSuite) TestQueueOutSelectsLaneByTemplate() {
	const verificationTemplate = "template.profilev1.contact.verification"

	testCases := []struct {
		name         string
		template     string
		internal     bool
		wantPriority bool
	}{
		{name: "service sending contact verification is latency critical", template: verificationTemplate,
			internal: true, wantPriority: true},
		{name: "user sending the verification template stays bulk", template: verificationTemplate,
			internal: false, wantPriority: false},
		{name: "service sending an untemplated message is bulk", template: "", internal: true, wantPriority: false},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res := s.CreateService(t, dep)

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				rec := &laneRecorder{}
				nb := business.NewNotificationBusiness(ctx, nil, rec, nil, nil,
					res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
					res.TemplateDataRepo, res.RouteRepo, business.WithPriorityTemplates(verificationTemplate))

				claims := &security.AuthenticationClaims{TenantID: "t", PartitionID: "p"}
				claims.Subject = "caller"
				if tc.internal {
					claims.Roles = []string{security.ConstantSystemInternalRole}
				}
				callerCtx := claims.ClaimsToContext(ctx)

				got, err := nb.QueueOut(callerCtx, &notificationv1.Notification{
					Language:    "en",
					Recipient:   &commonv1.ContactLink{ContactId: "contact-1"},
					Data:        "123456",
					Template:    tc.template,
					AutoRelease: true,
				})
				require.NoError(t, err)

				require.Len(t, rec.emits, 1)
				require.Equal(t, events.NotificationSaveEvent, rec.emits[0].name)
				require.Equal(t, tc.wantPriority, rec.emits[0].priority)

				n := rec.emits[0].payload.(*models.Notification)
				require.Equal(t, n.GetID(), got.GetId())
				require.Equal(t, commonv1.STATE_CREATED, got.GetState())
				require.Equal(t, commonv1.STATUS_QUEUED, got.GetStatus())
				require.Equal(t, models.InitialStatusID(n.GetID()), got.GetExtras().AsMap()["StatusID"])
				// Only a service's sign-in code ignores the recipient's opt-outs: STOP
				// must not lock anyone out of their account.
				require.Equal(t, tc.wantPriority, n.OptOutExempt)
			})
		}
	})
}

// Delivery reports for a priority send stay on the priority lane: the status save they
// trigger, and a fallback send it may schedule, are part of delivering the code.
func (s *LaneTestSuite) TestStatusUpdateKeepsPriorityLane() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res := s.CreateService(t, dep)

		tmpl, err := res.TemplateRepo.GetByName(ctx, verificationTemplateName)
		require.NoError(t, err)

		testCases := []struct {
			name         string
			templateID   string
			wantPriority bool
		}{
			{name: "verification code report", templateID: tmpl.GetID(), wantPriority: true},
			{name: "bulk send report", templateID: "", wantPriority: false},
		}
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				n := &models.Notification{OutBound: true, RecipientContactID: "c-1", TemplateID: tc.templateID}
				n.GenID(ctx)
				require.NoError(t, res.NotificationRepo.Create(ctx, n))

				rec := &laneRecorder{}
				nb := business.NewNotificationBusiness(ctx, nil, rec, nil, nil,
					res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
					res.TemplateDataRepo, res.RouteRepo, business.WithPriorityTemplates(verificationTemplateName))

				integration := &security.AuthenticationClaims{TenantID: "t", PartitionID: "p",
					Roles: []string{security.ConstantSystemInternalRole}}
				integration.Subject = "integration"
				_, err := nb.StatusUpdate(integration.ClaimsToContext(ctx), &commonv1.StatusUpdateRequest{
					Id: n.GetID(), State: commonv1.STATE_INACTIVE, Status: commonv1.STATUS_FAILED,
				})
				require.NoError(t, err)
				require.Len(t, rec.emits, 1)
				require.Equal(t, tc.wantPriority, rec.emits[0].priority)
			})
		}
	})
}

const verificationTemplateName = "template.profilev1.contact.verification"

// A report's state never moves a notification back before routing: the proto default
// (CREATED) becomes ACTIVE, and a failure is always INACTIVE.
func (s *LaneTestSuite) TestStatusUpdateNormalisesReportedState() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res := s.CreateService(t, dep)
		testCases := []struct {
			name      string
			state     commonv1.STATE
			status    commonv1.STATUS
			wantState commonv1.STATE
		}{
			{name: "delivered without a state", state: commonv1.STATE_CREATED, status: commonv1.STATUS_SUCCESSFUL, wantState: commonv1.STATE_ACTIVE},
			{name: "checked report", state: commonv1.STATE_CHECKED, status: commonv1.STATUS_IN_PROCESS, wantState: commonv1.STATE_ACTIVE},
			{name: "failure reported active", state: commonv1.STATE_ACTIVE, status: commonv1.STATUS_FAILED, wantState: commonv1.STATE_INACTIVE},
			{name: "delivered inactive", state: commonv1.STATE_INACTIVE, status: commonv1.STATUS_SUCCESSFUL, wantState: commonv1.STATE_INACTIVE},
		}
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				n := &models.Notification{OutBound: true, RecipientContactID: "c-1"}
				n.GenID(ctx)
				require.NoError(t, res.NotificationRepo.Create(ctx, n))
				rec := &laneRecorder{}
				nb := business.NewNotificationBusiness(ctx, nil, rec, nil, nil,
					res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
					res.TemplateDataRepo, res.RouteRepo)
				_, err := nb.StatusUpdate(ctx, &commonv1.StatusUpdateRequest{Id: n.GetID(), State: tc.state, Status: tc.status})
				require.NoError(t, err)
				require.Len(t, rec.emits, 1)
				require.Equal(t, int32(tc.wantState), rec.emits[0].payload.(models.NotificationStatus).State)
			})
		}
	})
}

// The data migrations name the Meta authentication template on the contact
// verification template, so sign-in codes reach a phone outside WhatsApp's 24-hour
// window: the code in the body and the copy-code button, in English only (20261204
// narrows the English-and-Swahili seed of 20261203).
func (s *LaneTestSuite) TestVerificationTemplateNamesTheWhatsAppAuthenticationTemplate() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res := s.CreateService(t, dep)
		tmpl, err := res.TemplateRepo.GetByName(ctx, verificationTemplateName)
		require.NoError(t, err)
		wa, ok := tmpl.Extra["whatsapp"].(map[string]any)
		require.True(t, ok, "extra.whatsapp: %v", tmpl.Extra)
		require.Equal(t, "stawi_login_code", wa["name"])
		require.Equal(t, "en", wa["language"])
		require.Equal(t, map[string]any{"en": "en"}, wa["languages"])
		require.Equal(t, []any{"code"}, wa["params"])
		require.Equal(t, []any{"code"}, wa["button_params"])
	})
}
