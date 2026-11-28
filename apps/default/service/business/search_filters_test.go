package business_test

import (
	"context"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"
)

// Search builds SQL from Extras keys and Properties names. Only exact,
// allow-listed columns (and payload.<key> via a parameterised jsonb match)
// may reach the query; anything else is rejected before any SQL runs.
func (nts *NotificationTestSuite) Test_notificationBusiness_SearchFilters() {
	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, resources := nts.CreateService(t, dep)

		seed := []struct {
			externalID string
			templateID string
			message    string
			payload    map[string]any
		}{
			{externalID: "flt-spring", templateID: "tmplspring00000000001", message: "spring sale starts today", payload: map[string]any{"campaign": "spring"}},
			{externalID: "flt-autumn", templateID: "tmplautumn00000000001", message: "autumnword clearance", payload: map[string]any{"campaign": "autumn"}},
		}
		for _, sd := range seed {
			st := models.NotificationStatus{
				State:  int32(commonv1.STATE_ACTIVE.Number()),
				Status: int32(commonv1.STATUS_QUEUED.Number()),
			}
			st.GenID(ctx)
			n := models.Notification{
				SenderContactID:  "epochTesting",
				Message:          sd.message,
				NotificationType: "email",
				LanguageID:       "9bsv0s23l8og00vgjqa0",
				TemplateID:       sd.templateID,
				ExternalID:       sd.externalID,
				Payload:          sd.payload,
				StatusID:         st.GetID(),
			}
			require.NoError(t, resources.NotificationRepo.Create(ctx, &n))
			st.NotificationID = n.GetID()
			require.NoError(t, resources.NotificationStatusRepo.Create(ctx, &st))
		}

		search := func(t *testing.T, req *commonv1.SearchRequest) ([]string, error) {
			t.Helper()
			var got []string
			err := resources.NotificationBusiness.Search(ctx, req,
				func(_ context.Context, batch []*notificationv1.Notification) error {
					for _, n := range batch {
						switch n.GetTemplate() {
						case "tmplspring00000000001":
							got = append(got, "flt-spring")
						case "tmplautumn00000000001":
							got = append(got, "flt-autumn")
						}
					}
					return nil
				})
			return got, err
		}
		extras := func(t *testing.T, m map[string]any) *structpb.Struct {
			t.Helper()
			s, err := structpb.NewStruct(m)
			require.NoError(t, err)
			return s
		}

		t.Run("allowed filters", func(t *testing.T) {
			cases := []struct {
				name string
				req  *commonv1.SearchRequest
				want []string
			}{
				{name: "column filter", req: &commonv1.SearchRequest{Extras: extras(t, map[string]any{"template_id": "tmplspring00000000001"})},
					want: []string{"flt-spring"}},
				{name: "payload key filter", req: &commonv1.SearchRequest{Extras: extras(t, map[string]any{"payload.campaign": "autumn"})},
					want: []string{"flt-autumn"}},
				{name: "column and payload filters combine", req: &commonv1.SearchRequest{Extras: extras(t, map[string]any{
					"template_id": "tmplspring00000000001", "payload.campaign": "autumn"})},
					want: nil},
				{name: "property adds an OR match and keeps the text match", req: &commonv1.SearchRequest{
					Query: "autumnword", Properties: []string{"external_id"}},
					want: []string{"flt-autumn"}},
				{name: "property matches the query against its column", req: &commonv1.SearchRequest{
					Query: "flt-spring", Properties: []string{"external_id", "transient_id"}},
					want: []string{"flt-spring"}},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					got, err := search(t, tc.req)
					require.NoError(t, err)
					require.ElementsMatch(t, tc.want, got)
				})
			}
		})

		t.Run("hostile filters are rejected", func(t *testing.T) {
			cases := []struct {
				name string
				req  *commonv1.SearchRequest
			}{
				{name: "extras key with OR", req: &commonv1.SearchRequest{Extras: extras(t, map[string]any{"id <> '' OR id": "x"})}},
				{name: "extras key with tautology and comment", req: &commonv1.SearchRequest{Extras: extras(t, map[string]any{"template_id = '' OR 1=1 --": "x"})}},
				{name: "extras key with semicolon", req: &commonv1.SearchRequest{Extras: extras(t, map[string]any{"template_id;DROP TABLE notifications": "x"})}},
				{name: "extras key in another case", req: &commonv1.SearchRequest{Extras: extras(t, map[string]any{"TEMPLATE_ID": "x"})}},
				{name: "extras unknown column", req: &commonv1.SearchRequest{Extras: extras(t, map[string]any{"password": "x"})}},
				{name: "payload key with quote", req: &commonv1.SearchRequest{Extras: extras(t, map[string]any{"payload.x' OR '1'='1": "x"})}},
				{name: "bare payload", req: &commonv1.SearchRequest{Extras: extras(t, map[string]any{"payload": "x"})}},
				{name: "non scalar value", req: &commonv1.SearchRequest{Extras: extras(t, map[string]any{"template_id": map[string]any{"a": 1}})}},
				{name: "property with OR", req: &commonv1.SearchRequest{Query: "x", Properties: []string{"id <> '' OR id"}}},
				{name: "property unknown column", req: &commonv1.SearchRequest{Query: "x", Properties: []string{"message_body"}}},
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					got, err := search(t, tc.req)
					require.Error(t, err)
					require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err), "err = %v", err)
					require.Empty(t, got)
				})
			}
		})
	})
}
