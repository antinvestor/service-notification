package authz

import (
	"context"
	"fmt"

	"github.com/pitabwire/frame/v3/security"
)

// StaffRoles are the roles that see every notification of their partition (one-time
// code content excepted). The member role holds notification_search and
// notification_status_view too (proto role bindings), but a member only sees
// notifications addressed to them. The service role is included: service principals
// normally carry the internal role and see everything anyway, and one that holds the
// service relation without it is treated like staff rather than like a member.
var StaffRoles = []string{RoleOwner, RoleAdmin, RoleOperator, RoleViewer, RoleService} //nolint:gochecknoglobals // role list

// StaffChecker answers whether the caller holds a staff role in the partition it acts in.
type StaffChecker struct {
	auth security.Authorizer
}

// NewStaffChecker checks roles through the given authorizer.
func NewStaffChecker(auth security.Authorizer) *StaffChecker {
	return &StaffChecker{auth: auth}
}

// IsStaff reports whether the caller holds one of StaffRoles on its partition in the
// notification namespace.
func (c *StaffChecker) IsStaff(ctx context.Context) (bool, error) {
	return c.holdsAny(ctx, StaffRoles)
}

// IsService reports whether the caller holds the service role on its partition in the
// notification namespace.
func (c *StaffChecker) IsService(ctx context.Context) (bool, error) {
	return c.holdsAny(ctx, []string{RoleService})
}

func (c *StaffChecker) holdsAny(ctx context.Context, roles []string) (bool, error) {
	claims := security.ClaimsFromContext(ctx)
	if claims == nil || claims.GetProfileID() == "" || claims.GetTenantID() == "" || claims.GetPartitionID() == "" {
		return false, nil
	}
	object := security.ObjectRef{
		Namespace: NamespaceNotifications,
		ID:        fmt.Sprintf("%s/%s", claims.GetTenantID(), claims.GetPartitionID()),
	}
	subject := security.SubjectRef{Namespace: NamespaceProfile, ID: claims.GetProfileID()}
	for _, role := range roles {
		result, err := c.auth.Check(ctx, security.CheckRequest{Object: object, Permission: role, Subject: subject})
		if err != nil {
			return false, err
		}
		if result.Allowed {
			return true, nil
		}
	}
	return false, nil
}
