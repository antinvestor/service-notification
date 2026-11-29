package business_test

import (
	"context"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/default/service/authz"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/apps/default/tests"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// PartitionScopeSuite runs the business layer as a role subject to row-level security,
// as deployed, with notifications in two partitions of one tenant.
type PartitionScopeSuite struct {
	tests.BaseTestSuite
}

func TestPartitionScopeSuite(t *testing.T) {
	suite.Run(t, new(PartitionScopeSuite))
}

const (
	scopeTenant     = "c2f4j7au6s7f91uqnojg"
	scopePartition1 = "c2f4j7au6s7f91uqnokg"
	scopePartition2 = "d7gi6lkpf2t67dlsqreg"
)

type caller struct {
	name      string
	internal  bool
	partition string // the token's partition; empty for a token without one
	header    string // partition sent in the tenancy headers (internal callers only)
	profile   string // the caller's profile id; random when empty
	role      string // a role seeded for the caller on its token's partition
}

func (c caller) subject() string {
	if c.profile != "" {
		return c.profile
	}
	return "caller-" + c.name
}

// seedRole writes the caller's role tuples; callers without a role get none.
func (s *PartitionScopeSuite) seedRole(ctx context.Context, svc *frame.Service, c caller) {
	if c.role == "" {
		return
	}
	s.SeedTenantRole(ctx, svc, scopeTenant, c.partition, c.subject(), c.role)
}

func (c caller) context(ctx context.Context) context.Context {
	claims := &security.AuthenticationClaims{
		TenantID:    scopeTenant,
		PartitionID: c.partition,
		AccessID:    util.IDString(),
	}
	claims.Subject = c.subject()
	if c.internal {
		claims.Roles = []string{security.ConstantSystemInternalRole}
	}
	ctx = claims.ClaimsToContext(ctx)
	if c.header != "" {
		ctx = security.EnrichTenancyClaims(ctx, scopeTenant, c.header, "")
	}
	return ctx
}

func seedScoped(t *testing.T, owner repository.NotificationRepository, partition, externalID string) *models.Notification {
	t.Helper()
	n := &models.Notification{
		RecipientContactID: "contact-1",
		Message:            "code for " + partition,
		NotificationType:   models.RouteTypeSMSForm,
		OutBound:           true,
		ExternalID:         externalID,
	}
	n.GenID(t.Context())
	n.TenantID = scopeTenant
	n.PartitionID = partition
	require.NoError(t, owner.Create(t.Context(), n))
	return n
}

// Reads are scoped to the caller's partition: the token's, or for an internal service the
// partition its tenancy headers name. A caller without a partition reads nothing.
func (s *PartitionScopeSuite) TestReadsAreScopedToCallerPartition() {
	testCases := []struct {
		caller     caller
		wantSeen   []int // indexes into the seeded notifications
		wantDenied bool
	}{
		{caller: caller{name: "viewer in partition 1", partition: scopePartition1, role: authz.RoleViewer}, wantSeen: []int{0}},
		{caller: caller{name: "service without tenancy headers", internal: true, partition: scopePartition1}, wantSeen: []int{0}},
		{caller: caller{name: "service with partition 2 headers", internal: true, partition: scopePartition1, header: scopePartition2}, wantSeen: []int{1}},
		{caller: caller{name: "service token without a partition", internal: true}, wantDenied: true},
		{caller: caller{name: "user token without a partition"}, wantDenied: true},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res, owner := s.CreateRestrictedService(t, dep)
		for _, tc := range testCases {
			s.seedRole(ctx, svc, tc.caller)
		}

		seeded := []*models.Notification{
			seedScoped(t, owner, scopePartition1, ""),
			seedScoped(t, owner, scopePartition2, ""),
		}

		for _, tc := range testCases {
			t.Run(tc.caller.name, func(t *testing.T) {
				callerCtx := tc.caller.context(ctx)

				var found []string
				err := res.NotificationBusiness.Search(callerCtx, &commonv1.SearchRequest{
					Cursor: &commonv1.PageCursor{Limit: 50},
				}, func(_ context.Context, batch []*notificationv1.Notification) error {
					for _, n := range batch {
						found = append(found, n.GetId())
					}
					return nil
				})

				if tc.wantDenied {
					require.Error(t, err)
					require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
					require.Empty(t, found)
					_, err = res.NotificationBusiness.Status(callerCtx, &commonv1.StatusRequest{Id: seeded[0].GetID()})
					require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err))
					return
				}
				require.NoError(t, err)

				var want []string
				for _, i := range tc.wantSeen {
					want = append(want, seeded[i].GetID())
				}
				require.ElementsMatch(t, want, found)

				for i, n := range seeded {
					_, statusErr := res.NotificationBusiness.Status(callerCtx, &commonv1.StatusRequest{Id: n.GetID()})
					visible := false
					for _, j := range tc.wantSeen {
						visible = visible || j == i
					}
					if visible {
						require.NotEqual(t, connect.CodePermissionDenied, connect.CodeOf(statusErr))
						continue
					}
					require.Error(t, statusErr, "Status must not reveal a notification of another partition")
				}
			})
		}
	})
}

// Provider delivery reports only carry the provider's message id, so the integrations
// update status without tenancy headers; that path stays cross-partition.
func (s *PartitionScopeSuite) TestStatusUpdateByExternalIDStaysCrossPartition() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res, owner := s.CreateRestrictedService(t, dep)

		n := seedScoped(t, owner, scopePartition2, "prov-"+util.RandomAlphaNumericString(8))
		integration := caller{internal: true, partition: scopePartition1}

		got, err := res.NotificationBusiness.StatusUpdate(integration.context(ctx), &commonv1.StatusUpdateRequest{
			ExternalId: n.ExternalID,
			State:      commonv1.STATE_ACTIVE,
			Status:     commonv1.STATUS_SUCCESSFUL,
		})
		require.NoError(t, err)
		require.Equal(t, n.GetID(), got.GetId())
	})
}

// Release changes rows, so it is scoped like the reads: a service cannot release another
// partition's notification by id.
func (s *PartitionScopeSuite) TestReleaseIsScopedToCallerPartition() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res, owner := s.CreateRestrictedService(t, dep)

		other := seedScoped(t, owner, scopePartition2, "")
		service := caller{internal: true, partition: scopePartition1}

		pipe, err := res.NotificationBusiness.Release(service.context(ctx), &notificationv1.ReleaseRequest{Id: []string{other.GetID()}})
		require.NoError(t, err)
		var released []*notificationv1.ReleaseResponse
		require.NoError(t, workerpool.ConsumeResultStream(ctx, pipe, func(r *notificationv1.ReleaseResponse) error {
			released = append(released, r)
			return nil
		}))

		stored, err := owner.GetByID(ctx, other.GetID())
		require.NoError(t, err)
		require.False(t, stored.IsReleased(), "another partition's notification must stay unreleased")
	})
}
