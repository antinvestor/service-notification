package business_test

import (
	"context"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/apps/default/tests"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/types/known/structpb"
)

// TemplatePartitionSuite runs template registration, sends and search as deployed:
// the runtime role is subject to row-level security, and the partitions belong to
// different tenants.
type TemplatePartitionSuite struct {
	tests.BaseTestSuite
}

func TestTemplatePartitionSuite(t *testing.T) {
	suite.Run(t, new(TemplatePartitionSuite))
}

const (
	sharedTemplate   = "template.test.partition.shared"
	rootOnlyTemplate = "template.test.partition.rootonly"
)

var (
	rootOwner = repository.TemplateOwner{TenantID: business.PlatformRootTenantID, PartitionID: business.PlatformRootPartitionID}
	ownerA    = repository.TemplateOwner{TenantID: "d7tenantaaaaaaaaaaaa", PartitionID: "d7partaaaaaaaaaaaaaa"}
	ownerB    = repository.TemplateOwner{TenantID: "d7tenantbbbbbbbbbbbb", PartitionID: "d7partbbbbbbbbbbbbbb"}
	ownerC    = repository.TemplateOwner{TenantID: "d7tenantcccccccccccc", PartitionID: "d7partcccccccccccccc"}
)

// serviceIn is an internal service whose token belongs to the root partition, acting
// in owner's partition through its tenancy headers (no headers when owner is root).
func serviceIn(ctx context.Context, owner repository.TemplateOwner) context.Context {
	claims := &security.AuthenticationClaims{
		TenantID:    rootOwner.TenantID,
		PartitionID: rootOwner.PartitionID,
		AccessID:    util.IDString(),
		Roles:       []string{security.ConstantSystemInternalRole},
	}
	claims.Subject = "service-test"
	ctx = claims.ClaimsToContext(ctx)
	if owner != rootOwner {
		ctx = security.EnrichTenancyClaims(ctx, owner.TenantID, owner.PartitionID, "")
	}
	return ctx
}

// userIn is an end user whose token belongs to owner's partition.
func userIn(ctx context.Context, owner repository.TemplateOwner) context.Context {
	claims := &security.AuthenticationClaims{TenantID: owner.TenantID, PartitionID: owner.PartitionID, AccessID: util.IDString()}
	claims.Subject = "user-" + owner.PartitionID
	return claims.ClaimsToContext(ctx)
}

func saveTemplate(ctx context.Context, t *testing.T, res *tests.ServiceResources, name, body string) *notificationv1.Template {
	t.Helper()
	payload, err := structpb.NewStruct(map[string]any{"text": body})
	require.NoError(t, err)
	tmpl, err := res.NotificationBusiness.TemplateSave(ctx,
		&notificationv1.TemplateSaveRequest{Name: name, LanguageCode: "en", Data: payload})
	require.NoError(t, err)
	return tmpl
}

// stored reads a partition's template of the given name and its English text body,
// bypassing tenancy.
func stored(ctx context.Context, t *testing.T, res *tests.ServiceResources, name string, owner repository.TemplateOwner) (*models.Template, string) {
	t.Helper()
	sys := repository.SystemScope(ctx, "test")
	tmpl, err := res.TemplateRepo.GetByNameIn(sys, name, owner)
	if data.ErrorIsNoRows(err) {
		return nil, ""
	}
	require.NoError(t, err)
	rows, err := res.TemplateDataRepo.GetByTemplateIDAndLanguageCode(sys, "en", tmpl.GetID())
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, owner.TenantID, rows[0].TenantID, "body rows belong to the template's tenancy")
	require.Equal(t, owner.PartitionID, rows[0].PartitionID)
	return tmpl, rows[0].Detail
}

// deployments lists the two ways the runtime reaches the database: as a role subject
// to row-level security, and as one that bypasses it (where an internal token without
// bound tenancy sees every partition, as in the reported bug).
var deployments = []struct {
	name       string
	restricted bool
}{{name: "rls", restricted: true}, {name: "bypass rls"}}

func (s *TemplatePartitionSuite) service(t *testing.T, dep *definition.DependencyOption, restricted bool) (
	context.Context, *tests.ServiceResources, repository.NotificationRepository) {
	t.Helper()
	if restricted {
		_, ctx, res, owner := s.CreateRestrictedService(t, dep)
		return ctx, res, owner
	}
	_, ctx, res := s.CreateService(t, dep)
	return ctx, res, res.NotificationRepo
}

func (s *TemplatePartitionSuite) Test_TemplateSave_WritesOnlyTheCallersPartition() {
	for _, d := range deployments {
		s.Run(d.name, func() { s.templateSaveWritesOnlyTheCallersPartition(d.restricted) })
	}
}

func (s *TemplatePartitionSuite) templateSaveWritesOnlyTheCallersPartition(restricted bool) {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, res, _ := s.service(t, dep, restricted)

		rootTmpl := saveTemplate(serviceIn(ctx, rootOwner), t, res, sharedTemplate, "root v1")
		bTmpl := saveTemplate(serviceIn(ctx, ownerB), t, res, sharedTemplate, "B v1")
		require.NotEqual(t, rootTmpl.GetId(), bTmpl.GetId(), "B gets its own copy")

		aTmpl := saveTemplate(serviceIn(ctx, ownerA), t, res, sharedTemplate, "A v1")
		require.NotEqual(t, rootTmpl.GetId(), aTmpl.GetId(), "A gets its own copy instead of updating root's")
		require.NotEqual(t, bTmpl.GetId(), aTmpl.GetId())

		got, body := stored(ctx, t, res, sharedTemplate, ownerA)
		require.Equal(t, aTmpl.GetId(), got.GetID())
		require.Equal(t, ownerA.TenantID, got.TenantID)
		require.Equal(t, ownerA.PartitionID, got.PartitionID)
		require.Equal(t, "A v1", body)

		again := saveTemplate(serviceIn(ctx, ownerA), t, res, sharedTemplate, "A v2")
		require.Equal(t, aTmpl.GetId(), again.GetId(), "a second save in A updates A's copy")

		for _, tc := range []struct {
			owner repository.TemplateOwner
			id    string
			body  string
		}{
			{owner: ownerA, id: aTmpl.GetId(), body: "A v2"},
			{owner: ownerB, id: bTmpl.GetId(), body: "B v1"},
			{owner: rootOwner, id: rootTmpl.GetId(), body: "root v1"},
		} {
			got, body := stored(ctx, t, res, sharedTemplate, tc.owner)
			require.Equal(t, tc.id, got.GetID())
			require.Equal(t, tc.body, body, "partition %s", tc.owner.PartitionID)
		}

		count, err := res.TemplateRepo.CountBy(repository.SystemScope(ctx, "test"), map[string]any{"name": sharedTemplate})
		require.NoError(t, err)
		require.EqualValues(t, 3, count, "one copy per partition, no duplicates")
	})
}

func (s *TemplatePartitionSuite) Test_SendAndSearch_UseTheCallersCopyElseRoot() {
	for _, d := range deployments {
		s.Run(d.name, func() { s.sendAndSearchUseTheCallersCopyElseRoot(d.restricted) })
	}
}

func (s *TemplatePartitionSuite) sendAndSearchUseTheCallersCopyElseRoot(restricted bool) {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, res, owner := s.service(t, dep, restricted)

		saveTemplate(serviceIn(ctx, rootOwner), t, res, sharedTemplate, "root shared")
		saveTemplate(serviceIn(ctx, rootOwner), t, res, rootOnlyTemplate, "root only")
		saveTemplate(serviceIn(ctx, ownerA), t, res, sharedTemplate, "A shared")
		saveTemplate(serviceIn(ctx, ownerB), t, res, sharedTemplate, "B shared")

		rootShared, _ := stored(ctx, t, res, sharedTemplate, rootOwner)
		rootOnly, _ := stored(ctx, t, res, rootOnlyTemplate, rootOwner)
		aShared, _ := stored(ctx, t, res, sharedTemplate, ownerA)

		callers := []struct {
			name       string
			ctx        context.Context
			wantShared string // template id a send of sharedTemplate uses
			wantBodies map[string]string
		}{
			{name: "service acting in A", ctx: serviceIn(ctx, ownerA), wantShared: aShared.GetID(),
				wantBodies: map[string]string{sharedTemplate: "A shared", rootOnlyTemplate: "root only"}},
			{name: "service acting in C, which has no copy", ctx: serviceIn(ctx, ownerC), wantShared: rootShared.GetID(),
				wantBodies: map[string]string{sharedTemplate: "root shared", rootOnlyTemplate: "root only"}},
			{name: "service without tenancy headers", ctx: serviceIn(ctx, rootOwner), wantShared: rootShared.GetID(),
				wantBodies: map[string]string{sharedTemplate: "root shared", rootOnlyTemplate: "root only"}},
			{name: "user in C", ctx: userIn(ctx, ownerC), wantShared: rootShared.GetID(),
				wantBodies: map[string]string{sharedTemplate: "root shared", rootOnlyTemplate: "root only"}},
		}

		for _, c := range callers {
			t.Run(c.name+" sends", func(t *testing.T) {
				for name, wantID := range map[string]string{sharedTemplate: c.wantShared, rootOnlyTemplate: rootOnly.GetID()} {
					status, err := res.NotificationBusiness.QueueOut(c.ctx, &notificationv1.Notification{
						Language:  "en",
						Recipient: &commonv1.ContactLink{ContactId: "contact-" + util.IDString()},
						Template:  name,
					})
					require.NoError(t, err)

					saved, err := frametests.WaitForConditionWithResult[models.Notification](ctx, func() (*models.Notification, error) {
						n, getErr := owner.GetByID(ctx, status.GetId())
						if data.ErrorIsNoRows(getErr) {
							return nil, nil
						}
						return n, getErr
					}, 10*time.Second, 100*time.Millisecond)
					require.NoError(t, err)
					require.Equal(t, wantID, saved.TemplateID, "template %s", name)
				}
			})

			t.Run(c.name+" searches", func(t *testing.T) {
				got := map[string]string{}
				err := res.NotificationBusiness.TemplateSearch(c.ctx,
					&notificationv1.TemplateSearchRequest{LanguageCode: "en", Count: 50},
					func(_ context.Context, batch []*notificationv1.Template) error {
						for _, tmpl := range batch {
							_, dup := got[tmpl.GetName()]
							require.False(t, dup, "%s listed twice", tmpl.GetName())
							require.Len(t, tmpl.GetData(), 1, "%s has its English body", tmpl.GetName())
							got[tmpl.GetName()] = tmpl.GetData()[0].GetDetail()
						}
						return nil
					})
				require.NoError(t, err)
				for name, body := range c.wantBodies {
					require.Equal(t, body, got[name], "template %s", name)
				}
				for name, body := range got {
					require.NotEqual(t, "B shared", body, "B's copy of %s is never visible outside B", name)
				}
			})
		}

		t.Run("root bodies are hidden from a partition's own tenancy", func(t *testing.T) {
			if !restricted {
				t.Skip("row-level security is bypassed in this deployment")
			}
			// Row-level security is in force for the runtime role, so the fallback must read
			// the root copy under the system scope.
			rows, err := res.TemplateDataRepo.GetByTemplateIDAndLanguageCode(userIn(ctx, ownerC), "en", rootShared.GetID())
			require.NoError(t, err)
			require.Empty(t, rows)
		})
	})
}

// An unauthenticated context (security disabled, as in local runs) keeps the previous
// lookup: the oldest copy of the name.
func (s *TemplatePartitionSuite) Test_UnauthenticatedCallersKeepThePreviousLookup() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res := s.CreateService(t, dep)

		status, err := res.NotificationBusiness.QueueOut(ctx, &notificationv1.Notification{
			Language:  "en",
			Recipient: &commonv1.ContactLink{ContactId: "contact-" + util.IDString()},
			Template:  "template.profilev1.contact.verification",
		})
		require.NoError(t, err)
		saved, err := frametests.WaitForConditionWithResult[models.Notification](ctx, func() (*models.Notification, error) {
			n, getErr := res.NotificationRepo.GetByID(ctx, status.GetId())
			if data.ErrorIsNoRows(getErr) {
				return nil, nil
			}
			return n, getErr
		}, 10*time.Second, 100*time.Millisecond)
		require.NoError(t, err)
		require.Equal(t, "9bsv0s23l8og00vgjq90", saved.TemplateID, "the seeded root template")
	})
}
