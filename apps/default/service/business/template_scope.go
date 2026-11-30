package business

import (
	"context"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/telemetry"
	"github.com/pitabwire/util"
	"go.opentelemetry.io/otel/attribute"
)

// newLegacyTemplateLookupCounter counts sends whose template was found only by the
// legacy lookup, by template name and caller partition (tenant_id and partition_id
// are attached by frame from the caller's claims as well).
func newLegacyTemplateLookupCounter() telemetry.Counter {
	return telemetry.NewBusinessMetrics("service-notification").Counter(
		"template_legacy_lookup_total",
		"Sends whose template was found neither in the caller's partition nor in the root partition",
	)
}

// Platform root tenancy: templates registered there are the shared defaults every
// partition falls back to.
const (
	PlatformRootTenantID    = repository.PlatformRootTenantID
	PlatformRootPartitionID = repository.PlatformRootPartitionID
)

// WithRootTemplatePartition sets the tenancy whose templates every partition falls
// back to (the platform root partition by default). Empty values keep the default.
func WithRootTemplatePartition(tenantID, partitionID string) Option {
	return func(nb *notificationBusiness) {
		owner := repository.TemplateOwner{TenantID: tenantID, PartitionID: partitionID}
		if owner.Valid() {
			nb.rootTemplates = owner
		}
	}
}

// callerTemplateOwner returns the partition the request acts in: the token's tenancy
// or, for an internal service, the tenancy it names in its X-Tenant-Id and
// X-Partition-Id headers (frame applies those to the claims after the tenancy access
// check). The bool is false when the context carries no complete tenancy.
func callerTemplateOwner(ctx context.Context) (repository.TemplateOwner, bool) {
	claims := security.ClaimsFromContext(ctx)
	if claims == nil {
		return repository.TemplateOwner{}, false
	}
	owner := repository.TemplateOwner{TenantID: claims.GetTenantID(), PartitionID: claims.GetPartitionID()}
	return owner, owner.Valid()
}

// resolveTemplate finds the template a send in the caller's partition uses: the
// caller's partition's own copy, else the root partition's copy. Callers without a
// partition, and templates found in neither, keep the previous lookup (the oldest
// copy the caller can see), so senders whose templates live elsewhere keep working;
// such a fallback is logged and counted so it can be retired.
//
// TODO: remove the legacy lookup once the template_legacy_lookup_total counter and its
// warnings stay at zero. The out queue already refuses to render a template that is
// neither the notification's partition's nor root's, so a send that takes this path
// with a tenancy is queued but fails to render.
func (nb *notificationBusiness) resolveTemplate(ctx context.Context, name string) (*models.Template, error) {
	owner, hasOwner := callerTemplateOwner(ctx)
	if hasOwner {
		t, err := nb.templateRepo.GetByNameIn(ctx, name, owner)
		if err == nil || !data.ErrorIsNoRows(err) {
			return t, err
		}
	}
	if !hasOwner || owner != nb.rootTemplates {
		t, err := nb.templateRepo.GetByNameIn(ctx, name, nb.rootTemplates)
		if err == nil || !data.ErrorIsNoRows(err) {
			return t, err
		}
	}

	t, err := nb.templateRepo.GetByName(ctx, name)
	if err == nil && hasOwner {
		nb.legacyTemplateLookups.Add(ctx, 1,
			attribute.String("template", name), attribute.String("caller_partition", owner.PartitionID))
		util.Log(ctx).WithFields(map[string]any{
			"template_name":      name,
			"template_id":        t.GetID(),
			"template_partition": t.PartitionID,
			"caller_partition":   owner.PartitionID,
		}).Warn("template found neither in the caller's partition nor in the root partition; using the oldest visible copy")
	}
	return t, err
}
