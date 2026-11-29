package business

import (
	"context"
	"strings"

	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/security"
)

// staffChecker reports whether the caller holds a staff role, or the service role, in
// its partition (authz.StaffChecker).
type staffChecker interface {
	IsStaff(ctx context.Context) (bool, error)
	IsService(ctx context.Context) (bool, error)
}

// WithStaffChecker sets how staff are told apart from members. Without one, every
// authenticated user who is not an internal service is treated as a member.
func WithStaffChecker(c staffChecker) Option {
	return func(nb *notificationBusiness) {
		nb.staff = c
	}
}

// WithSensitiveTemplates names templates whose content (one-time codes) is shown only to
// the recipient and to internal services.
func WithSensitiveTemplates(names ...string) Option {
	return func(nb *notificationBusiness) {
		for _, name := range names {
			if name = strings.TrimSpace(name); name != "" {
				nb.sensitiveTemplates[name] = struct{}{}
			}
		}
	}
}

// readerScope describes what the caller may read within its partition.
type readerScope struct {
	// recipientOnly limits reads to notifications addressed to profileID.
	recipientOnly bool
	// seesSensitive shows sensitive content of notifications not addressed to the caller.
	seesSensitive bool
	profileID     string
}

// scopeReader decides what the caller may read. Internal services and unauthenticated
// contexts (security off) read everything. Staff (owner, admin, operator, viewer) read
// their partition but not other users' one-time codes. Anyone else, the member role
// included, reads only notifications addressed to their own profile.
func (nb *notificationBusiness) scopeReader(ctx context.Context) (readerScope, error) {
	claims := security.ClaimsFromContext(ctx)
	if claims == nil || claims.IsInternalSystem() {
		return readerScope{seesSensitive: true}, nil
	}
	scope := readerScope{profileID: claims.GetProfileID()}
	if nb.staff != nil {
		staff, err := nb.staff.IsStaff(ctx)
		if err != nil {
			return scope, err
		}
		if staff {
			return scope, nil
		}
	}
	if scope.profileID == "" {
		return scope, connect.NewError(connect.CodePermissionDenied, "the caller has no profile to read notifications for")
	}
	scope.recipientOnly = true
	return scope, nil
}

// visible reports whether the scope may see n at all.
func (s readerScope) visible(n *models.Notification) bool {
	return !s.recipientOnly || n.RecipientProfileID == s.profileID
}

// sensitiveTemplateIDs resolves the sensitive template names to the ids of every
// template row with those names, in every partition. A send stores the id QueueOut
// resolved for its sender (often a root-partition row the reader's partition cannot
// see), so resolving under the reader's tenancy would miss it.
func (nb *notificationBusiness) sensitiveTemplateIDs(ctx context.Context) (map[string]struct{}, error) {
	ids := make(map[string]struct{}, len(nb.sensitiveTemplates))
	if len(nb.sensitiveTemplates) == 0 {
		return ids, nil
	}
	names := make([]string, 0, len(nb.sensitiveTemplates))
	for name := range nb.sensitiveTemplates {
		names = append(names, name)
		ids[name] = struct{}{} // notifications saved without an id lookup carry the name
	}
	found, err := nb.templateRepo.IDsByName(ctx, names...)
	if err != nil {
		return nil, err
	}
	for _, id := range found {
		ids[id] = struct{}{}
	}
	return ids, nil
}

// sensitiveFilter returns the AND filter that keeps sensitive notifications out of
// content-matching searches for a reader who may not see their content: matching
// payload keys or message text would confirm a guessed code without returning it.
// Lookups by id or other metadata still find them (redacted).
func (s readerScope) sensitiveFilter(sensitive map[string]struct{}, and, or map[string]any) (string, []string, bool) {
	if s.seesSensitive || len(sensitive) == 0 {
		return "", nil, false
	}
	_, payloadFilter := and[payloadFilterClause]
	if !payloadFilter && len(or) == 0 {
		return "", nil, false
	}
	ids := make([]string, 0, len(sensitive))
	for id := range sensitive {
		ids = append(ids, id)
	}
	return "template_id NOT IN ?", ids, true
}

// redact removes the message content of a sensitive notification the caller is not the
// recipient of.
func (s readerScope) redact(n *models.Notification, sensitive map[string]struct{}) {
	if s.seesSensitive || (s.profileID != "" && n.RecipientProfileID == s.profileID) {
		return
	}
	if _, ok := sensitive[n.TemplateID]; !ok {
		return
	}
	n.Message = ""
	n.Payload = nil
}
