package business_test

import (
	"context"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/apps/default/service/authz"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"
)

// A verification code sent in a child partition carries the template id QueueOut
// resolves for the internal sender: the root partition's template row, which staff of the
// child partition cannot read. Their view must still be redacted, and search filters on
// the code or the message text must not let them confirm a guess.
func (s *PartitionScopeSuite) TestChildPartitionStaffCannotReadOrProbeCodes() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res, owner := s.CreateRestrictedService(t, dep)

		sender := caller{name: "service-profile", internal: true, partition: scopePartition1, header: scopePartition2}
		tmpl, err := res.TemplateRepo.GetByName(sender.context(ctx), verificationTemplate)
		require.NoError(t, err)
		require.NotEqual(t, scopePartition2, tmpl.PartitionID, "precondition: the template row is not in the child partition")

		status := &models.NotificationStatus{State: int32(commonv1.STATE_ACTIVE), Status: int32(commonv1.STATUS_SUCCESSFUL)}
		status.GenID(ctx)
		status.TenantID, status.PartitionID = scopeTenant, scopePartition2
		n := &models.Notification{
			RecipientProfileID: "victim-" + util.RandomAlphaNumericString(6),
			Message:            "your code is 482913", Payload: data.JSONMap{"code": "482913"},
			TemplateID: tmpl.GetID(), OutBound: true, StatusID: status.GetID(), NotificationType: models.RouteTypeSMSForm,
		}
		n.GenID(ctx)
		n.TenantID, n.PartitionID = scopeTenant, scopePartition2
		status.NotificationID = n.GetID()
		require.NoError(t, owner.Create(ctx, n))
		require.NoError(t, res.NotificationStatusRepo.Create(
			caller{name: "seed", internal: true, partition: scopePartition2}.context(ctx), status))

		viewer := caller{name: "viewer2", partition: scopePartition2, role: authz.RoleViewer}
		s.seedRole(ctx, svc, viewer)
		viewerCtx := viewer.context(ctx)

		found, err := searchAll(viewerCtx, t, res.NotificationBusiness)
		require.NoError(t, err)
		got := found[n.GetID()]
		require.NotNil(t, got, "staff still see the notification")
		require.NotContains(t, got.GetData(), "482913")
		require.NotContains(t, got.GetPayload().AsMap(), "code")

		hits := func(req *commonv1.SearchRequest) int {
			req.Cursor = &commonv1.PageCursor{Limit: 5}
			count := 0
			require.NoError(t, res.NotificationBusiness.Search(viewerCtx, req,
				func(_ context.Context, b []*notificationv1.Notification) error { count += len(b); return nil }))
			return count
		}
		byCode := func(code string) *commonv1.SearchRequest {
			ex, _ := structpb.NewStruct(map[string]any{"payload.code": code, "id": n.GetID()})
			return &commonv1.SearchRequest{Extras: ex}
		}
		require.Zero(t, hits(byCode("111111")))
		require.Zero(t, hits(byCode("482913")), "a payload filter must not confirm the code")
		require.Zero(t, hits(&commonv1.SearchRequest{Query: "482913", IdQuery: n.GetID()}),
			"a full-text query must not confirm the code")
		require.Equal(t, 1, hits(&commonv1.SearchRequest{IdQuery: n.GetID()}), "looking it up by id still works")
	})
}
