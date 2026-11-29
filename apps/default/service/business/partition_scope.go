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
