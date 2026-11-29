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
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
)

const verificationTemplate = "template.profilev1.contact.verification"

func seedCode(t *testing.T, owner repository.NotificationRepository, statuses repository.NotificationStatusRepository,
	templateID, recipient string) *models.Notification {
	t.Helper()
	status := &models.NotificationStatus{State: int32(commonv1.STATE_ACTIVE), Status: int32(commonv1.STATUS_SUCCESSFUL)}
	status.GenID(t.Context())
	status.TenantID = scopeTenant
	status.PartitionID = scopePartition1
	n := &models.Notification{
		RecipientProfileID: recipient,
		RecipientContactID: "contact-" + recipient,
		Message:            "your code is 482913",
		Payload:            data.JSONMap{"code": "482913", "verification_id": util.IDString()},
		TemplateID:         templateID,
		NotificationType:   models.RouteTypeSMSForm,
		OutBound:           true,
		StatusID:           status.GetID(),
	}
	n.GenID(t.Context())
	n.TenantID = scopeTenant
	n.PartitionID = scopePartition1
	status.NotificationID = n.GetID()
	require.NoError(t, owner.Create(t.Context(), n))
	// Internal callers skip row-level security, so this context can write any partition.
	serviceCtx := caller{name: "seeder", internal: true, partition: scopePartition1}.context(t.Context())
	require.NoError(t, statuses.Create(serviceCtx, status))
	return n
}

func searchAll(ctx context.Context, t *testing.T, res interface {
	Search(context.Context, *commonv1.SearchRequest, func(context.Context, []*notificationv1.Notification) error) error
}) (map[string]*notificationv1.Notification, error) {
	t.Helper()
	found := map[string]*notificationv1.Notification{}
	err := res.Search(ctx, &commonv1.SearchRequest{Cursor: &commonv1.PageCursor{Limit: 50}},
		func(_ context.Context, batch []*notificationv1.Notification) error {
			for _, n := range batch {
				found[n.GetId()] = n
			}
			return nil
		})
	return found, err
}

// The member role holds notification_search and notification_status_view, and every
// user of a partition can be a member. Members only see notifications addressed to
// them; a verification code's content reaches no one but its recipient and services.
func (s *PartitionScopeSuite) TestMembersSeeOnlyTheirOwnNotifications() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res, owner := s.CreateRestrictedService(t, dep)

		tmpl, err := res.TemplateRepo.GetByName(ctx, verificationTemplate)
		require.NoError(t, err)
		alice := "alice-" + util.RandomAlphaNumericString(6)
		bob := "bob-" + util.RandomAlphaNumericString(6)
		toAlice := seedCode(t, owner, res.NotificationStatusRepo, tmpl.GetID(), alice)
		toBob := seedCode(t, owner, res.NotificationStatusRepo, tmpl.GetID(), bob)

		member := caller{name: "member", partition: scopePartition1, profile: alice, role: authz.RoleMember}
		viewer := caller{name: "viewer", partition: scopePartition1, role: authz.RoleViewer}
		service := caller{name: "service", internal: true, partition: scopePartition1}
		serviceRole := caller{name: "service role without internal token", partition: scopePartition1, role: authz.RoleService}
		for _, c := range []caller{member, viewer, serviceRole} {
			s.seedRole(ctx, svc, c)
		}

		testCases := []struct {
			caller      caller
			wantSeen    []*models.Notification
			wantContent map[string]bool // notification id -> code content visible
		}{
			{caller: member, wantSeen: []*models.Notification{toAlice},
				wantContent: map[string]bool{toAlice.GetID(): true}},
			{caller: viewer, wantSeen: []*models.Notification{toAlice, toBob},
				wantContent: map[string]bool{toAlice.GetID(): false, toBob.GetID(): false}},
			{caller: serviceRole, wantSeen: []*models.Notification{toAlice, toBob},
				wantContent: map[string]bool{toAlice.GetID(): false, toBob.GetID(): false}},
			{caller: service, wantSeen: []*models.Notification{toAlice, toBob},
				wantContent: map[string]bool{toAlice.GetID(): true, toBob.GetID(): true}},
		}

		for _, tc := range testCases {
			t.Run(tc.caller.name, func(t *testing.T) {
				callerCtx := tc.caller.context(ctx)
				found, searchErr := searchAll(callerCtx, t, res.NotificationBusiness)
				require.NoError(t, searchErr)

				var wantIDs, gotIDs []string
				for _, n := range tc.wantSeen {
					wantIDs = append(wantIDs, n.GetID())
				}
				for id := range found {
					gotIDs = append(gotIDs, id)
				}
				require.ElementsMatch(t, wantIDs, gotIDs)

				for id, visible := range tc.wantContent {
					n := found[id]
					if visible {
						require.Contains(t, n.GetData(), "482913")
						require.Equal(t, "482913", n.GetPayload().AsMap()["code"])
						continue
					}
					require.NotContains(t, n.GetData(), "482913", "code text must not reach a non-recipient")
					require.NotContains(t, n.GetPayload().AsMap(), "code", "code payload must not reach a non-recipient")
				}

				for _, n := range []*models.Notification{toAlice, toBob} {
					_, statusErr := res.NotificationBusiness.Status(callerCtx, &commonv1.StatusRequest{Id: n.GetID()})
					_, seen := found[n.GetID()]
					if seen {
						require.NoError(t, statusErr)
					} else {
						require.Error(t, statusErr, "Status must not reveal another user's notification")
					}
				}
			})
		}
	})
}

// StatusUpdate by notification id is scoped like Status for users; the integrations,
// which report by id and by provider id without tenancy headers, keep their reach as
// internal services. Lookups by provider id are for services only.
func (s *PartitionScopeSuite) TestStatusUpdateScope() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res, owner := s.CreateRestrictedService(t, dep)

		other := seedScoped(t, owner, scopePartition2, "prov-"+util.RandomAlphaNumericString(8))
		own := seedScoped(t, owner, scopePartition1, "prov-"+util.RandomAlphaNumericString(8))
		admin := caller{name: "admin", partition: scopePartition1, role: authz.RoleAdmin}
		s.seedRole(ctx, svc, admin)
		integration := caller{name: "integration", internal: true, partition: scopePartition1}

		update := func(c caller, id, externalID string) error {
			_, err := res.NotificationBusiness.StatusUpdate(c.context(ctx), &commonv1.StatusUpdateRequest{
				Id: id, ExternalId: externalID, State: commonv1.STATE_ACTIVE, Status: commonv1.STATUS_SUCCESSFUL,
			})
			return err
		}

		require.NoError(t, update(admin, own.GetID(), ""), "own partition by id")
		require.Error(t, update(admin, other.GetID(), ""), "another partition by id")
		require.Equal(t, connect.CodePermissionDenied, connect.CodeOf(update(admin, "", own.ExternalID)),
			"provider id lookups are for services")

		require.NoError(t, update(integration, other.GetID(), ""), "integration reports by id across partitions")
		require.NoError(t, update(integration, "", other.ExternalID), "integration reports by provider id")
	})
}
