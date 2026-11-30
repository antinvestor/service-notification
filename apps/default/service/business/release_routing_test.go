package business_test

import (
	"context"
	"errors"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"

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

// A row routed before the routing markers existed (route recorded, no claim) whose last
// status was not a delivery status keeps routed_at empty after the backfill. Release
// must not send it again.
func (s *LaneTestSuite) TestReleaseSkipsLegacyRoutedRows() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res := s.CreateService(t, dep)
		rec := &laneRecorder{}
		nb := business.NewNotificationBusiness(ctx, svc.WorkManager(), rec, nil, nil,
			res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
			res.TemplateDataRepo, res.RouteRepo)

		released := time.Now().Add(-48 * time.Hour)
		n := &models.Notification{OutBound: true, RecipientContactID: "contact-1", RouteID: "route-legacy",
			ReleasedAt: &released, State: int32(commonv1.STATE_ACTIVE)}
		n.GenID(ctx)
		require.NoError(t, res.NotificationRepo.Create(ctx, n))
		require.NoError(t, res.NotificationRepo.Pool().DB(ctx, false).Exec(
			"UPDATE notifications SET modified_at = ? WHERE id = ?", released, n.GetID()).Error)

		pipe, err := nb.Release(ctx, &notificationv1.ReleaseRequest{Id: []string{n.GetID()}})
		require.NoError(t, err)
		require.NoError(t, workerpool.ConsumeResultStream(ctx, pipe, func(*notificationv1.ReleaseResponse) error { return nil }))
		for _, e := range rec.emits {
			require.NotEqual(t, events.NotificationOutRouteEvent, e.name, "a legacy routed row is not sent again")
		}
	})
}

// failingRouteOnce fails the first routing emit.
type failingRouteOnce struct {
	laneRecorder
	failed bool
}

func (f *failingRouteOnce) Emit(ctx context.Context, name string, payload any) error {
	if name == events.NotificationOutRouteEvent && !f.failed {
		f.failed = true
		return errors.New("queue unavailable")
	}
	return f.laneRecorder.Emit(ctx, name, payload)
}

// When Release cannot emit the routing step, a retried Release routes the code at once
// instead of after the claim timeout.
func (s *LaneTestSuite) TestRetriedReleaseRoutesAfterEmitFailure() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res := s.CreateService(t, dep)
		rec := &failingRouteOnce{}
		nb := business.NewNotificationBusiness(ctx, svc.WorkManager(), rec, nil, nil,
			res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
			res.TemplateDataRepo, res.RouteRepo)
		n := &models.Notification{OutBound: true, RecipientContactID: "contact-1"}
		n.GenID(ctx)
		require.NoError(t, events.NewNotificationSave(ctx, &laneRecorder{}, res.NotificationRepo, res.NotificationStatusRepo).Execute(ctx, n))

		release := func() error {
			pipe, err := nb.Release(ctx, &notificationv1.ReleaseRequest{Id: []string{n.GetID()}})
			require.NoError(t, err)
			return workerpool.ConsumeResultStream(ctx, pipe, func(*notificationv1.ReleaseResponse) error { return nil })
		}
		require.Error(t, release())
		require.NoError(t, release())

		routes := 0
		for _, e := range rec.emits {
			if e.name == events.NotificationOutRouteEvent {
				routes++
			}
		}
		require.Equal(t, 1, routes)
	})
}

// A send with a client route id whose routing emit failed (claim given back) is not a
// legacy row: Release must route it.
func (s *LaneTestSuite) TestReleaseRoutesClientRouteAfterEmitFailure() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res := s.CreateService(t, dep)
		released := time.Now()
		n := &models.Notification{OutBound: true, RecipientContactID: "contact-1", RouteID: "client-route", ReleasedAt: &released}
		n.GenID(ctx)
		failing := &failingRouteOnce{}
		require.Error(t, events.NewNotificationSave(ctx, failing, res.NotificationRepo, res.NotificationStatusRepo).Execute(ctx, n))

		rec := &laneRecorder{}
		nb := business.NewNotificationBusiness(ctx, svc.WorkManager(), rec, nil, nil,
			res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
			res.TemplateDataRepo, res.RouteRepo)
		pipe, err := nb.Release(ctx, &notificationv1.ReleaseRequest{Id: []string{n.GetID()}})
		require.NoError(t, err)
		require.NoError(t, workerpool.ConsumeResultStream(ctx, pipe, func(*notificationv1.ReleaseResponse) error { return nil }))
		routes := 0
		for _, e := range rec.emits {
			if e.name == events.NotificationOutRouteEvent {
				routes++
			}
		}
		require.Equal(t, 1, routes)
	})
}

// Release re-routes a released outbound notification whose routing never happened, but
// never an inbound one: inbound notifications are not sent anywhere.
func (s *LaneTestSuite) TestReleaseReroutesOnlyOutbound() {
	testCases := []struct {
		name      string
		outbound  bool
		wantRoute bool
	}{
		{name: "outbound released but never routed is re-routed", outbound: true, wantRoute: true},
		{name: "inbound released but never routed is left alone", outbound: false, wantRoute: false},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res := s.CreateService(t, dep)

		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				rec := &laneRecorder{}
				nb := business.NewNotificationBusiness(ctx, svc.WorkManager(), rec, nil, nil,
					res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
					res.TemplateDataRepo, res.RouteRepo)

				released := time.Now()
				n := &models.Notification{OutBound: tc.outbound, RecipientContactID: "contact-1", Message: "hello",
					ReleasedAt: &released, State: int32(commonv1.STATE_CHECKED)}
				n.GenID(ctx)
				require.NoError(t, res.NotificationRepo.Create(ctx, n))

				pipe, err := nb.Release(ctx, &notificationv1.ReleaseRequest{Id: []string{n.GetID()}})
				require.NoError(t, err)
				require.NoError(t, workerpool.ConsumeResultStream(ctx, pipe, func(*notificationv1.ReleaseResponse) error { return nil }))

				routes := 0
				for _, e := range rec.emits {
					if e.name == events.NotificationOutRouteEvent {
						routes++
						require.Equal(t, n.GetID(), e.payload)
					}
				}
				stored, err := res.NotificationRepo.GetByID(ctx, n.GetID())
				require.NoError(t, err)
				if tc.wantRoute {
					require.Equal(t, 1, routes)
					require.True(t, stored.RoutingClaimed, "re-routing takes the routing claim")
					return
				}
				require.Zero(t, routes, "an inbound notification is never sent out")
				require.False(t, stored.RoutingClaimed, "and its routing is not claimed")
			})
		}
	})
}
