package business_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	tenancyv1 "buf.build/gen/go/antinvestor/tenancy/protocolbuffers/go/tenancy/v1"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/layouts"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/apps/default/tests"
	"github.com/antinvestor/service-notification/pkg/templating"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// LayoutSuite runs the email layout business against Postgres, as a role subject to
// row-level security (and, where it matters, one that bypasses it), with this
// partition tree:
//
//	tenant T: root ─ child ─ grandchild        (root's parent is the platform root,
//	                                            in another tenant)
//	tenant U: other (its parent is T's root: another tenant)
type LayoutSuite struct {
	tests.BaseTestSuite
}

func TestLayoutSuite(t *testing.T) {
	suite.Run(t, new(LayoutSuite))
}

var (
	layoutRoot       = repository.TemplateOwner{TenantID: "d8tenanttttttttttttt", PartitionID: "d8rootrrrrrrrrrrrrrr"}
	layoutChild      = repository.TemplateOwner{TenantID: layoutRoot.TenantID, PartitionID: "d8childcccccccccccccc"}
	layoutGrandchild = repository.TemplateOwner{TenantID: layoutRoot.TenantID, PartitionID: "d8grandggggggggggggg"}
	layoutOther      = repository.TemplateOwner{TenantID: "d8tenantuuuuuuuuuuuu", PartitionID: "d8otheroooooooooooooo"}
)

// fakePartitions is the tenancy service's view of the partition tree. Like the
// tenancy service, GetPartitionParents returns at most fakeParentsDepth ancestors,
// from the top down, without those the caller may not see (hidden).
type fakePartitions struct {
	mu     sync.Mutex
	calls  int
	tree   map[string]*tenancyv1.PartitionObject
	hidden map[string]bool
}

const fakeParentsDepth = 5

func newFakePartitions() *fakePartitions {
	p := func(owner repository.TemplateOwner, parent string) *tenancyv1.PartitionObject {
		return &tenancyv1.PartitionObject{Id: owner.PartitionID, TenantId: owner.TenantID, ParentId: parent}
	}
	return &fakePartitions{hidden: map[string]bool{}, tree: map[string]*tenancyv1.PartitionObject{
		rootOwner.PartitionID:        p(rootOwner, ""),
		layoutRoot.PartitionID:       p(layoutRoot, rootOwner.PartitionID),
		layoutChild.PartitionID:      p(layoutChild, layoutRoot.PartitionID),
		layoutGrandchild.PartitionID: p(layoutGrandchild, layoutChild.PartitionID),
		layoutOther.PartitionID:      p(layoutOther, layoutRoot.PartitionID),
	}}
}

func (f *fakePartitions) GetPartitionParents(_ context.Context, req *tenancyv1.GetPartitionParentsRequest) (
	*tenancyv1.GetPartitionParentsResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	p, ok := f.tree[req.GetId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "no such partition")
	}
	if f.hidden[p.GetId()] {
		return nil, connect.NewError(connect.CodePermissionDenied, "not visible")
	}
	var parents []*tenancyv1.PartitionObject
	for depth := 0; depth < fakeParentsDepth && p.GetParentId() != ""; depth++ {
		if p, ok = f.tree[p.GetParentId()]; !ok {
			break
		}
		if !f.hidden[p.GetId()] {
			parents = append([]*tenancyv1.PartitionObject{p}, parents...)
		}
	}
	return &tenancyv1.GetPartitionParentsResponse{Data: parents}, nil
}

type layoutEnv struct {
	ctx      context.Context
	layouts  business.LayoutBusiness
	resolver *layouts.Resolver
	repo     repository.LayoutRepository
	tree     *fakePartitions
}

func (s *LayoutSuite) env(t *testing.T, dep *definition.DependencyOption, restricted bool) layoutEnv {
	t.Helper()
	if restricted {
		svc, ctx, _, _ := s.CreateRestrictedService(t, dep)
		return s.build(ctx, svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName), svc.WorkManager())
	}
	svc, ctx, _ := s.CreateService(t, dep)
	return s.build(ctx, svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName), svc.WorkManager())
}

func (s *LayoutSuite) build(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) layoutEnv {
	repo := repository.NewLayoutRepository(ctx, dbPool, workMan)
	tree := newFakePartitions()
	resolver := layouts.NewResolver(repo, tree)
	return layoutEnv{ctx: ctx, layouts: business.NewLayoutBusiness(repo, resolver), resolver: resolver, repo: repo, tree: tree}
}

func brandLayout(name string) templating.Layout {
	return templating.Layout{
		HTML:  `<html><body><h1>` + name + ` {{.Brand.Name}}</h1>{{.Content}}</body></html>`,
		Brand: templating.Brand{Name: name, PrimaryColor: "#112233"},
	}
}

func requireCode(t *testing.T, err error, code connect.Code) {
	t.Helper()
	require.Error(t, err)
	var ce *connect.Error
	require.True(t, errors.As(err, &ce), "connect error, got %v", err)
	require.Equal(t, code, ce.Code(), err.Error())
}

func (s *LayoutSuite) TestResolutionOrder_PartitionThenAncestorsThenDefault() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.env(t, dep, true)
		resolve := func(owner repository.TemplateOwner) layouts.Resolved {
			t.Helper()
			r, err := e.resolver.Resolve(e.ctx, owner.TenantID, owner.PartitionID)
			require.NoError(t, err)
			return r
		}

		// Nothing set anywhere: the platform layout.
		r := resolve(layoutGrandchild)
		require.Equal(t, layouts.SourceDefault, r.Source)
		require.Equal(t, templating.DefaultLayoutHTML(), r.Layout.HTML)

		// The tenant root's layout reaches every descendant.
		_, err := e.layouts.Save(userIn(e.ctx, layoutRoot), brandLayout("Root"))
		require.NoError(t, err)
		r = resolve(layoutGrandchild)
		require.Equal(t, layouts.SourceInherited, r.Source)
		require.Equal(t, layoutRoot.PartitionID, r.PartitionID)
		require.Equal(t, "Root", r.Layout.Brand.Name)
		require.Equal(t, layouts.SourcePartition, resolve(layoutRoot).Source)

		// The nearest ancestor wins.
		_, err = e.layouts.Save(userIn(e.ctx, layoutChild), brandLayout("Child"))
		require.NoError(t, err)
		r = resolve(layoutGrandchild)
		require.Equal(t, layouts.SourceInherited, r.Source)
		require.Equal(t, "Child", r.Layout.Brand.Name)

		// The partition's own layout wins.
		_, err = e.layouts.Save(userIn(e.ctx, layoutGrandchild), brandLayout("Grandchild"))
		require.NoError(t, err)
		r = resolve(layoutGrandchild)
		require.Equal(t, layouts.SourcePartition, r.Source)
		require.Equal(t, "Grandchild", r.Layout.Brand.Name)
		require.Equal(t, 1, r.Version)

		// Deleting falls back to the parent, then the root, then the default.
		view, err := e.layouts.Delete(userIn(e.ctx, layoutGrandchild))
		require.NoError(t, err)
		require.Equal(t, layouts.SourceInherited, view.Source)
		require.Equal(t, "Child", view.Brand.Name)
		_, err = e.layouts.Delete(userIn(e.ctx, layoutChild))
		require.NoError(t, err)
		require.Equal(t, "Root", resolve(layoutGrandchild).Layout.Brand.Name)
		_, err = e.layouts.Delete(userIn(e.ctx, layoutRoot))
		require.NoError(t, err)
		require.Equal(t, layouts.SourceDefault, resolve(layoutGrandchild).Source)

		// The built-in layout can be turned off.
		off := layouts.NewResolver(e.repo, e.tree, layouts.WithDefaultLayout(false))
		r, err = off.Resolve(e.ctx, layoutGrandchild.TenantID, layoutGrandchild.PartitionID)
		require.NoError(t, err)
		require.Equal(t, layouts.SourceNone, r.Source)
		require.False(t, r.Wraps())
	})
}

func (s *LayoutSuite) TestTenancyIsolation() {
	for _, d := range deployments {
		s.Run(d.name, func() {
			s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
				e := s.env(t, dep, d.restricted)

				// The platform root partition (another tenant, T's root's parent) has a layout.
				_, err := e.layouts.Save(serviceIn(e.ctx, rootOwner), brandLayout("Platform"))
				require.NoError(t, err)
				_, err = e.layouts.Save(userIn(e.ctx, layoutRoot), brandLayout("TenantT"))
				require.NoError(t, err)

				// T's root does not inherit the platform root's layout: it is another tenant.
				e.resolver.Invalidate(e.ctx, layoutRoot.TenantID)
				r, err := e.resolver.Resolve(e.ctx, layoutRoot.TenantID, layoutRoot.PartitionID)
				require.NoError(t, err)
				require.Equal(t, "TenantT", r.Layout.Brand.Name)

				// U's partition, whose parent is T's root, never reads T's layout.
				r, err = e.resolver.Resolve(e.ctx, layoutOther.TenantID, layoutOther.PartitionID)
				require.NoError(t, err)
				require.Equal(t, layouts.SourceDefault, r.Source)
				view, err := e.layouts.Get(userIn(e.ctx, layoutOther))
				require.NoError(t, err)
				require.Equal(t, layouts.SourceDefault, view.Source)

				// A user of U sees no versions of T and cannot roll back to them.
				versions, err := e.layouts.Versions(userIn(e.ctx, layoutOther), 0)
				require.NoError(t, err)
				require.Empty(t, versions)
				_, err = e.layouts.Rollback(userIn(e.ctx, layoutOther), 1)
				requireCode(t, err, connect.CodeNotFound)
				_, err = e.layouts.Delete(userIn(e.ctx, layoutOther))
				requireCode(t, err, connect.CodeNotFound)

				// A save lands in the caller's partition only, also for an internal service
				// acting in a partition through its tenancy headers.
				_, err = e.layouts.Save(serviceIn(e.ctx, layoutOther), brandLayout("TenantU"))
				require.NoError(t, err)
				sys := repository.SystemScope(e.ctx, "test")
				for owner, want := range map[repository.TemplateOwner]string{
					rootOwner: "Platform", layoutRoot: "TenantT", layoutOther: "TenantU",
				} {
					latest, latestErr := e.repo.Latest(sys, owner)
					require.NoError(t, latestErr)
					require.NotNil(t, latest)
					require.Equal(t, owner.TenantID, latest.TenantID)
					require.Equal(t, owner.PartitionID, latest.PartitionID)
					require.Equal(t, want, layouts.LayoutOf(latest).Brand.Name)
				}

				// Under row-level security U's scope cannot even see T's rows when it names
				// them; the business layer never names another partition (above).
				rows, verErr := e.repo.Versions(userIn(e.ctx, layoutOther), layoutRoot, 10)
				require.NoError(t, verErr)
				if d.restricted {
					require.Empty(t, rows, "row-level security hides T's rows from U's scope")
				} else {
					require.NotEmpty(t, rows, "without row-level security only the business layer's scoping applies")
				}

				// A caller without a partition is refused.
				noPartition := userIn(e.ctx, repository.TemplateOwner{TenantID: layoutRoot.TenantID})
				_, err = e.layouts.Save(noPartition, brandLayout("x"))
				requireCode(t, err, connect.CodePermissionDenied)
			})
		})
	}
}

func (s *LayoutSuite) TestVersioningRollbackAndAudit() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.env(t, dep, true)
		admin := userIn(e.ctx, layoutChild)

		// Brand variables alone are a complete setup: the platform html is used.
		v1, err := e.layouts.Save(admin, templating.Layout{Brand: templating.Brand{Name: "Stawi CV", PrimaryColor: "#0b8457"}})
		require.NoError(t, err)
		require.Equal(t, 1, v1.Version)
		require.Equal(t, layouts.SourcePartition, v1.Source)
		require.Equal(t, templating.DefaultLayoutHTML(), v1.HTML)
		require.Equal(t, "user-"+layoutChild.PartitionID, v1.Author)
		require.False(t, v1.CreatedAt.IsZero())

		v2, err := e.layouts.Save(admin, brandLayout("Second"))
		require.NoError(t, err)
		require.Equal(t, 2, v2.Version)

		v3, err := e.layouts.Rollback(admin, 1)
		require.NoError(t, err)
		require.Equal(t, 3, v3.Version)
		require.Equal(t, "Stawi CV", v3.Brand.Name)
		require.Equal(t, templating.DefaultLayoutHTML(), v3.HTML)

		_, err = e.layouts.Delete(admin)
		require.NoError(t, err)
		_, err = e.layouts.Delete(admin)
		requireCode(t, err, connect.CodeNotFound)

		_, err = e.layouts.Rollback(admin, 4)
		requireCode(t, err, connect.CodeInvalidArgument)
		_, err = e.layouts.Rollback(admin, 9)
		requireCode(t, err, connect.CodeNotFound)
		_, err = e.layouts.Rollback(admin, 0)
		requireCode(t, err, connect.CodeInvalidArgument)

		v5, err := e.layouts.Rollback(admin, 2)
		require.NoError(t, err)
		require.Equal(t, 5, v5.Version)
		require.Equal(t, "Second", v5.Brand.Name)

		versions, err := e.layouts.Versions(admin, 0)
		require.NoError(t, err)
		got := make([]string, 0, len(versions))
		for _, v := range versions {
			got = append(got, fmt.Sprintf("%d:%s:%d", v.Version, v.Action, v.SourceVersion))
			require.Equal(t, "user-"+layoutChild.PartitionID, v.Author, "every change records who made it")
			require.False(t, v.CreatedAt.IsZero())
		}
		require.Equal(t, []string{"5:rolled_back:2", "4:deleted:0", "3:rolled_back:1", "2:saved:0", "1:saved:0"}, got)
		require.Empty(t, versions[1].HTML, "a delete stores no content")

		limited, err := e.layouts.Versions(admin, 2)
		require.NoError(t, err)
		require.Len(t, limited, 2)
	})
}

func (s *LayoutSuite) TestValidationFailureStoresNothing() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.env(t, dep, true)
		admin := userIn(e.ctx, layoutChild)
		for name, l := range map[string]templating.Layout{
			"no slot":    {HTML: "<html><body>none</body></html>"},
			"script":     {HTML: "{{.Content}}<script>alert(1)</script>"},
			"handler":    {HTML: `<div onclick="x()">{{.Content}}</div>`},
			"bad colour": {Brand: templating.Brand{PrimaryColor: "red"}},
		} {
			_, err := e.layouts.Save(admin, l)
			requireCode(t, err, connect.CodeInvalidArgument)
			var le *templating.LayoutError
			require.ErrorAs(t, err, &le, name)
		}
		versions, err := e.layouts.Versions(admin, 0)
		require.NoError(t, err)
		require.Empty(t, versions)
	})
}

func (s *LayoutSuite) TestCacheInvalidation() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.env(t, dep, true)
		_, err := e.layouts.Save(userIn(e.ctx, layoutRoot), brandLayout("One"))
		require.NoError(t, err)

		r, err := e.resolver.Resolve(e.ctx, layoutGrandchild.TenantID, layoutGrandchild.PartitionID)
		require.NoError(t, err)
		require.Equal(t, "One", r.Layout.Brand.Name)
		calls := e.tree.calls

		// A write that bypasses the business layer is not seen: the result is cached
		// (and so is the partition chain, so tenancy is not asked again).
		row := &models.EmailLayout{LayoutVersion: 2, Action: models.LayoutActionSaved,
			VersionKey: models.EmailLayoutVersionKey(layoutRoot.TenantID, layoutRoot.PartitionID, 2),
			HTML:       brandLayout("Sneaky").HTML}
		row.TenantID, row.PartitionID = layoutRoot.TenantID, layoutRoot.PartitionID
		require.NoError(t, e.repo.Append(repository.SystemScope(e.ctx, "test"), row))
		r, err = e.resolver.Resolve(e.ctx, layoutGrandchild.TenantID, layoutGrandchild.PartitionID)
		require.NoError(t, err)
		require.Equal(t, "One", r.Layout.Brand.Name)
		require.Equal(t, calls, e.tree.calls)

		// A save through the business layer invalidates the tenant's cached layouts,
		// descendants included.
		_, err = e.layouts.Save(userIn(e.ctx, layoutRoot), brandLayout("Three"))
		require.NoError(t, err)
		r, err = e.resolver.Resolve(e.ctx, layoutGrandchild.TenantID, layoutGrandchild.PartitionID)
		require.NoError(t, err)
		require.Equal(t, "Three", r.Layout.Brand.Name)
		require.Equal(t, 3, r.Version)

		// So do a rollback and a delete.
		_, err = e.layouts.Rollback(userIn(e.ctx, layoutRoot), 1)
		require.NoError(t, err)
		r, err = e.resolver.Resolve(e.ctx, layoutGrandchild.TenantID, layoutGrandchild.PartitionID)
		require.NoError(t, err)
		require.Equal(t, "One", r.Layout.Brand.Name)
		_, err = e.layouts.Delete(userIn(e.ctx, layoutRoot))
		require.NoError(t, err)
		r, err = e.resolver.Resolve(e.ctx, layoutGrandchild.TenantID, layoutGrandchild.PartitionID)
		require.NoError(t, err)
		require.Equal(t, layouts.SourceDefault, r.Source)
	})
}

func (s *LayoutSuite) TestConcurrentSavesGetDistinctVersions() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.env(t, dep, true)
		const writers = 3
		var wg sync.WaitGroup
		errs := make(chan error, writers)
		for i := range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := e.layouts.Save(userIn(e.ctx, layoutChild), brandLayout(fmt.Sprintf("W%d", i)))
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		saved := 0
		for err := range errs {
			if err == nil {
				saved++
				continue
			}
			requireCode(t, err, connect.CodeAborted)
		}
		versions, err := e.layouts.Versions(userIn(e.ctx, layoutChild), 0)
		require.NoError(t, err)
		require.Len(t, versions, saved)
		for i, v := range versions {
			require.Equal(t, saved-i, v.Version)
		}
	})
}

func (s *LayoutSuite) TestPreview() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.env(t, dep, true)
		admin := userIn(e.ctx, layoutChild)

		// The layout in force (the default) with the built-in sample.
		p, err := e.layouts.Preview(admin, &business.LayoutPreviewRequest{})
		require.NoError(t, err)
		require.True(t, p.Wrapped)
		require.Contains(t, p.HTML, "Hello Jane")
		require.Contains(t, p.HTML, "<!DOCTYPE html>")

		// A draft layout with a sample template and payload; nothing is stored.
		draft := brandLayout("Draft")
		draft.TextFooter = "-- {{.Brand.Name}}"
		p, err = e.layouts.Preview(admin, &business.LayoutPreviewRequest{
			Layout: &draft, HTML: `<p>Hi {{.name}}</p>`, Text: "Hi {{.name}}", Subject: "For {{.name}}",
			Payload: map[string]any{"name": "<Ann>"},
		})
		require.NoError(t, err)
		require.Equal(t, `<html><body><h1>Draft Draft</h1><p>Hi &lt;Ann&gt;</p></body></html>`, p.HTML)
		require.Equal(t, "Hi <Ann>\n\n-- Draft", p.Text)
		require.Equal(t, "For <Ann>", p.Subject)
		versions, err := e.layouts.Versions(admin, 0)
		require.NoError(t, err)
		require.Empty(t, versions)

		// A full document sample is shown as sent: unwrapped.
		p, err = e.layouts.Preview(admin, &business.LayoutPreviewRequest{Layout: &draft, HTML: `<html><body>Own</body></html>`})
		require.NoError(t, err)
		require.False(t, p.Wrapped)
		require.Equal(t, `<html><body>Own</body></html>`, p.HTML)

		// An invalid draft reports its problems.
		bad := templating.Layout{HTML: "<p>no slot</p>"}
		_, err = e.layouts.Preview(admin, &business.LayoutPreviewRequest{Layout: &bad})
		requireCode(t, err, connect.CodeInvalidArgument)

		// A sample that does not parse is an invalid argument too.
		_, err = e.layouts.Preview(admin, &business.LayoutPreviewRequest{HTML: "{{if}}"})
		requireCode(t, err, connect.CodeInvalidArgument)
	})
}

// Preview renders whatever a viewer sends it under the same limits as a send, so
// a runaway sample is refused quickly instead of exhausting the API pod.
func (s *LayoutSuite) TestPreview_RefusesRunawayRenders() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.env(t, dep, true)
		viewer := userIn(e.ctx, layoutChild)
		bomb := `{{range 5000000}}<p>{{$.Brand.Name}}</p>{{end}}{{.Content}}`
		cases := []struct {
			name string
			req  business.LayoutPreviewRequest
		}{
			{"range bomb layout", business.LayoutPreviewRequest{Layout: &templating.Layout{HTML: bomb}}},
			{"oversized html", business.LayoutPreviewRequest{HTML: `{{range 50000}}{{printf "%1000s" "x"}}{{end}}`}},
			{"looping html", business.LayoutPreviewRequest{HTML: `{{range 2000000000}}{{end}}`}},
			{"oversized text", business.LayoutPreviewRequest{Text: `{{range 50000}}{{printf "%1000s" "x"}}{{end}}`}},
			{"oversized subject", business.LayoutPreviewRequest{Subject: `{{range 100}}{{printf "%100s" "x"}}{{end}}`}},
			{"wide printf subject", business.LayoutPreviewRequest{Subject: `{{printf "%999999999d" 1}}`}},
			{"straight-line css value actions", business.LayoutPreviewRequest{
				HTML:    `<p style="color:` + strings.Repeat(`{{.v}}`, 40_000) + `">`,
				Payload: map[string]any{"v": strings.Repeat("a", 256<<10-1) + ";"},
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				start := time.Now()
				_, err := e.layouts.Preview(viewer, &tc.req)
				require.Less(t, time.Since(start), 2*time.Second, "the preview was not stopped early")
				requireCode(t, err, connect.CodeInvalidArgument)
			})
		}
	})
}

// An ancestor the tenancy service no longer has ends the chain instead of failing
// (and retrying) every send.
func (s *LayoutSuite) TestMissingAncestorEndsTheChain() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.env(t, dep, true)
		_, err := e.layouts.Save(userIn(e.ctx, layoutChild), brandLayout("Child"))
		require.NoError(t, err)
		e.tree.mu.Lock()
		delete(e.tree.tree, layoutRoot.PartitionID)
		e.tree.mu.Unlock()

		r, err := e.resolver.Resolve(e.ctx, layoutGrandchild.TenantID, layoutGrandchild.PartitionID)
		require.NoError(t, err)
		require.Equal(t, "Child", r.Layout.Brand.Name)
	})
}

// The ancestor chain is read with one tenancy call when the tree is shallow, and
// a chain deeper than the tenancy service returns at once is read in a few calls.
func (s *LayoutSuite) TestAncestorChainUsesFewTenancyCalls() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.env(t, dep, true)
		_, err := e.layouts.Save(userIn(e.ctx, layoutRoot), brandLayout("Root"))
		require.NoError(t, err)
		e.tree.mu.Lock()
		e.tree.calls = 0
		e.tree.mu.Unlock()
		r, err := e.resolver.Resolve(e.ctx, layoutGrandchild.TenantID, layoutGrandchild.PartitionID)
		require.NoError(t, err)
		require.Equal(t, "Root", r.Layout.Brand.Name)
		require.Equal(t, layouts.SourceInherited, r.Source)
		require.Equal(t, 1, e.tree.calls)

		// Eight more levels under the grandchild: deeper than one call returns.
		e.tree.mu.Lock()
		parent := layoutGrandchild.PartitionID
		for i := range 8 {
			id := fmt.Sprintf("d8deep%014d", i)
			e.tree.tree[id] = &tenancyv1.PartitionObject{Id: id, TenantId: layoutRoot.TenantID, ParentId: parent}
			parent = id
		}
		e.tree.calls = 0
		e.tree.mu.Unlock()

		r, err = e.resolver.Resolve(e.ctx, layoutRoot.TenantID, parent)
		require.NoError(t, err)
		require.Equal(t, "Root", r.Layout.Brand.Name, "inherited through ten levels")
		require.Equal(t, 3, e.tree.calls)
	})
}

// An ancestor the tenancy service leaves out (one this service may not see) ends
// the chain there: the partition does not inherit from above the gap.
func (s *LayoutSuite) TestHiddenAncestorEndsTheChain() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.env(t, dep, true)
		_, err := e.layouts.Save(userIn(e.ctx, layoutRoot), brandLayout("Root"))
		require.NoError(t, err)
		e.tree.mu.Lock()
		// Make the partition above the root part of this tenant, with a layout, so a
		// chain that skipped the gap would inherit it.
		e.tree.tree[rootOwner.PartitionID].TenantId = layoutRoot.TenantID
		e.tree.hidden[layoutRoot.PartitionID] = true
		e.tree.mu.Unlock()
		above := repository.TemplateOwner{TenantID: layoutRoot.TenantID, PartitionID: rootOwner.PartitionID}
		_, err = e.layouts.Save(userIn(e.ctx, above), brandLayout("Above the gap"))
		require.NoError(t, err)

		// The grandchild's chain is grandchild, child, then the gap where the root was:
		// neither the hidden root's layout nor the one above it applies.
		r, err := e.resolver.Resolve(e.ctx, layoutGrandchild.TenantID, layoutGrandchild.PartitionID)
		require.NoError(t, err)
		require.Equal(t, layouts.SourceDefault, r.Source)

		// The root itself may not be read: its own layout still applies.
		r, err = e.resolver.Resolve(e.ctx, layoutRoot.TenantID, layoutRoot.PartitionID)
		require.NoError(t, err)
		require.Equal(t, "Root", r.Layout.Brand.Name)
		require.Equal(t, layouts.SourcePartition, r.Source)
	})
}

// An ancestor in the DELETED state ends the chain like a missing one.
func (s *LayoutSuite) TestDeletedAncestorEndsTheChain() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.env(t, dep, true)
		_, err := e.layouts.Save(userIn(e.ctx, layoutRoot), brandLayout("Root"))
		require.NoError(t, err)
		e.tree.mu.Lock()
		e.tree.tree[layoutChild.PartitionID].State = commonv1.STATE_DELETED
		e.tree.mu.Unlock()

		r, err := e.resolver.Resolve(e.ctx, layoutGrandchild.TenantID, layoutGrandchild.PartitionID)
		require.NoError(t, err)
		require.Equal(t, layouts.SourceDefault, r.Source)
	})
}
