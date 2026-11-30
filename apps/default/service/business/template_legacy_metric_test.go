package business_test

import (
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// legacyLookups returns the data points of the legacy template lookup counter.
func legacyLookups(t *testing.T, reader *sdkmetric.ManualReader) []metricdata.DataPoint[int64] {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(t.Context(), &rm))
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == "template_legacy_lookup_total" {
				return m.Data.(metricdata.Sum[int64]).DataPoints
			}
		}
	}
	return nil
}

func attr(set attribute.Set, key string) string {
	v, _ := set.Value(attribute.Key(key))
	return v.AsString()
}

// A send whose template exists only in a third partition is resolved by the legacy
// lookup (where the caller sees every partition), and each such send is counted by
// template and caller partition; sends resolved in the caller's or the root
// partition are not.
func (s *TemplatePartitionSuite) Test_LegacyTemplateLookupIsCounted() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res := s.CreateService(t, dep)

		reader := sdkmetric.NewManualReader()
		prev := otel.GetMeterProvider()
		otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
		t.Cleanup(func() { otel.SetMeterProvider(prev) })

		nb := business.NewNotificationBusiness(ctx, svc.WorkManager(), &laneRecorder{}, nil, nil,
			res.NotificationRepo, res.NotificationStatusRepo, res.LanguageRepo, res.TemplateRepo,
			res.TemplateDataRepo, res.RouteRepo)

		const elsewhere = "template.test.legacy.elsewhere"
		tmpl := &models.Template{Name: elsewhere}
		tmpl.TenantID, tmpl.PartitionID = ownerB.TenantID, ownerB.PartitionID
		require.NoError(t, res.TemplateRepo.Create(repository.SystemScope(ctx, "test"), tmpl))

		send := func(name string) {
			t.Helper()
			_, err := nb.QueueOut(serviceIn(ctx, ownerA), &notificationv1.Notification{
				Language: "en", Template: name, Recipient: &commonv1.ContactLink{ContactId: "contact-1"},
			})
			require.NoError(t, err)
		}

		send("template.profilev1.contact.verification") // the seeded root template
		require.Empty(t, legacyLookups(t, reader), "a root template is not a legacy lookup")

		send(elsewhere)
		send(elsewhere)

		points := legacyLookups(t, reader)
		require.Len(t, points, 1)
		require.EqualValues(t, 2, points[0].Value)
		require.Equal(t, elsewhere, attr(points[0].Attributes, "template"))
		require.Equal(t, ownerA.PartitionID, attr(points[0].Attributes, "caller_partition"))
		require.Equal(t, ownerA.PartitionID, attr(points[0].Attributes, "partition_id"))
	})
}
