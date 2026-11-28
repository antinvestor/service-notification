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

// Contact verification codes go on the priority lane; other sends stay on the shared
// queue. Either way a send is one save event carrying the notification, and the response
// names the initial status the save handler writes.
func (s *LaneTestSuite) TestQueueOutSelectsLaneByTemplate() {
	const verificationTemplate = "template.profilev1.contact.verification"

	testCases := []struct {
		name         string
		template     string
		wantPriority bool
	}{
		{name: "contact verification is latency critical", template: verificationTemplate, wantPriority: true},
		{name: "untemplated send is bulk", template: "", wantPriority: false},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res := s.CreateService(t, dep)

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				rec := &laneRecorder{}
				nb := business.NewNotificationBusiness(ctx, nil, rec, nil, nil,
					res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
					res.TemplateDataRepo, res.RouteRepo, business.WithPriorityTemplates(verificationTemplate))

				got, err := nb.QueueOut(ctx, &notificationv1.Notification{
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
			})
		}
	})
}
