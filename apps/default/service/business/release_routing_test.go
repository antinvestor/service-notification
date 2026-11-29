package business_test

import (
	"testing"

	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/events"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/stretchr/testify/require"
)

// Release and the save handler gate routing on the same claim: a save redelivered after
// Release does not route again, nor does a second Release while routing is pending.
func (s *LaneTestSuite) TestReleaseAndSaveRouteOnce() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res := s.CreateService(t, dep)

		rec := &laneRecorder{}
		nb := business.NewNotificationBusiness(ctx, svc.WorkManager(), rec, nil, nil,
			res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
			res.TemplateDataRepo, res.RouteRepo)
		save := events.NewNotificationSave(ctx, rec, res.NotificationRepo, res.NotificationStatusRepo)

		n := &models.Notification{OutBound: true, RecipientContactID: "contact-1", Message: "deferred"}
		n.GenID(ctx)
		require.NoError(t, save.Execute(ctx, n))

		release := func() {
			pipe, err := nb.Release(ctx, &notificationv1.ReleaseRequest{Id: []string{n.GetID()}})
			require.NoError(t, err)
			require.NoError(t, workerpool.ConsumeResultStream(ctx, pipe, func(*notificationv1.ReleaseResponse) error { return nil }))
		}
		release()

		redelivered := *n
		redelivered.Version = 0
		require.NoError(t, save.Execute(ctx, &redelivered))
		release()

		routes := 0
		for _, e := range rec.emits {
			if e.name == events.NotificationOutRouteEvent {
				routes++
			}
		}
		require.Equal(t, 1, routes, "one route for one release")
	})
}

// Release routes a verification code on the priority lane when an internal service asks,
// like the sweeper, and on the shared queue for anyone else.
func (s *LaneTestSuite) TestReleaseKeepsPriorityLaneForServices() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res := s.CreateService(t, dep)
		tmpl, err := res.TemplateRepo.GetByName(ctx, verificationTemplateName)
		require.NoError(t, err)

		for _, tc := range []struct {
			name     string
			internal bool
			want     bool
		}{{"internal service", true, true}, {"user", false, false}} {
			t.Run(tc.name, func(t *testing.T) {
				rec := &laneRecorder{}
				nb := business.NewNotificationBusiness(ctx, svc.WorkManager(), rec, nil, nil,
					res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
					res.TemplateDataRepo, res.RouteRepo, business.WithPriorityTemplates(verificationTemplateName))
				n := &models.Notification{OutBound: true, RecipientContactID: "contact-1", TemplateID: tmpl.GetID()}
				n.GenID(ctx)
				require.NoError(t, events.NewNotificationSave(ctx, rec, res.NotificationRepo, res.NotificationStatusRepo).Execute(ctx, n))

				claims := &security.AuthenticationClaims{TenantID: "t", PartitionID: "p"}
				claims.Subject = "caller"
				if tc.internal {
					claims.Roles = []string{security.ConstantSystemInternalRole}
				}
				pipe, err := nb.Release(claims.ClaimsToContext(ctx), &notificationv1.ReleaseRequest{Id: []string{n.GetID()}})
				require.NoError(t, err)
				require.NoError(t, workerpool.ConsumeResultStream(ctx, pipe, func(*notificationv1.ReleaseResponse) error { return nil }))

				var lanes []bool
				for _, e := range rec.emits {
					if e.name == events.NotificationOutRouteEvent {
						lanes = append(lanes, e.priority)
					}
				}
				require.Equal(t, []bool{tc.want}, lanes)
			})
		}
	})
}
