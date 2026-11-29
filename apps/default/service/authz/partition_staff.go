package authz

import (
	"context"
	"fmt"

	"github.com/pitabwire/frame/v3/security"
)

// StaffRoles are the roles that see every notification of their partition. The member
// role holds notification_search and notification_status_view too (proto role
// bindings), but a member only sees notifications addressed to them.
var StaffRoles = []string{RoleOwner, RoleAdmin, RoleOperator, RoleViewer} //nolint:gochecknoglobals // role list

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
	claims := security.ClaimsFromContext(ctx)
	if claims == nil || claims.GetProfileID() == "" || claims.GetTenantID() == "" || claims.GetPartitionID() == "" {
		return false, nil
	}
	object := security.ObjectRef{
		Namespace: NamespaceNotifications,
		ID:        fmt.Sprintf("%s/%s", claims.GetTenantID(), claims.GetPartitionID()),
	}
	subject := security.SubjectRef{Namespace: NamespaceProfile, ID: claims.GetProfileID()}
	for _, role := range StaffRoles {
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
