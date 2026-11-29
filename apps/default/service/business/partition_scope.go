package business

import (
	"context"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/tenancy"
)

// errNoPartitionScope is returned to a caller whose request names no partition.
func errNoPartitionScope() error {
	return connect.NewError(connect.CodePermissionDenied, "the request is not scoped to a partition")
}

// partitionScoped binds the database scope of a read to the caller's partition.
//
// Frame lets internal service tokens skip row-level security, and with no tenancy bound
// the policy matches every row, so a service reading without tenancy headers saw every
// partition's notifications. Reads use the partition the request was authorised for
// (the token's, or the one an internal service names in its tenancy headers, which the
// tenancy access check has already approved) and never skip it. A caller without a
// partition is refused rather than given every row. Unauthenticated contexts (the
// service running without security, as in local runs) are left unchanged.
func partitionScoped(ctx context.Context) (context.Context, error) {
	if security.ClaimsFromContext(ctx) == nil {
		return ctx, nil
	}
	current := tenancy.ClaimsFromContext(ctx)
	if current == nil || current.TenantID == "" || len(current.PartitionIDs) == 0 {
		return ctx, errNoPartitionScope()
	}
	scoped := *current.Normalize() //nolint:misspell // frame API name
	scoped.Skip = false
	if scoped.TenantID == "" || len(scoped.PartitionIDs) == 0 {
		return ctx, errNoPartitionScope()
	}
	return tenancy.WithClaims(ctx, &scoped), nil
}

// statusUpdateScoped scopes a StatusUpdate lookup. Internal services keep reaching every
// partition: the integrations report delivery by notification id and by provider id
// without tenancy headers (pkg/events/status_update.go). Users are scoped to their
// partition like Status, and may not look notifications up by provider id.
func statusUpdateScoped(ctx context.Context, id string) (context.Context, error) {
	claims := security.ClaimsFromContext(ctx)
	if claims == nil || claims.IsInternalSystem() {
		return ctx, nil
	}
	if id == "" {
		return ctx, connect.NewError(connect.CodePermissionDenied,
			"status updates by provider id are reserved for internal services")
	}
	return partitionScoped(ctx)
}
