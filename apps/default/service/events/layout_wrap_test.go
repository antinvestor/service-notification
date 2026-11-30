package events

import (
	"context"
	"errors"
	"testing"

	tenancyv1 "buf.build/gen/go/antinvestor/tenancy/protocolbuffers/go/tenancy/v1"
	"github.com/antinvestor/service-notification/apps/default/service/layouts"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/pkg/templating"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
)

const (
	wrapTenant    = "d9tenanttttttttttttt"
	wrapPartition = "d9partppppppppppppppp"
	wrapLanguage  = "9bsv0s23l8og00vgjqa0"
)

type wrapPartitions struct{ err error }

func (p wrapPartitions) GetPartitionParents(_ context.Context, _ *tenancyv1.GetPartitionParentsRequest) (
	*tenancyv1.GetPartitionParentsResponse, error) {
	if p.err != nil {
		return nil, p.err
	}
	return &tenancyv1.GetPartitionParentsResponse{}, nil
}

type wrapEnv struct {
	ctx          context.Context
	event        *NotificationOutQueue
	layoutRepo   repository.LayoutRepository
	templateRepo repository.TemplateRepository
	dataRepo     repository.TemplateDataRepository
}

func (s *NotificationOutQueueTestSuite) wrapEnv(t *testing.T, dep *definition.DependencyOption, opts ...layouts.Option) wrapEnv {
	ctx, dataRepo, templateRepo := s.createServiceWithTemplates(t, dep)
	svc := frame.FromContext(ctx)
	layoutRepo := repository.NewLayoutRepository(ctx, svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName), svc.WorkManager())
	resolver := layouts.NewResolver(layoutRepo, wrapPartitions{}, opts...)
	event := &NotificationOutQueue{templateDataRepo: dataRepo, templateRepo: templateRepo,
		languageRepo: s.languageRepo(ctx), layouts: resolver}
	return wrapEnv{ctx: ctx, event: event, layoutRepo: layoutRepo, templateRepo: templateRepo, dataRepo: dataRepo}
}

// template stores a template of the test partition with the given bodies.
func (e wrapEnv) template(t *testing.T, extra data.JSONMap, bodies map[string]string) *models.Template {
	tmpl := &models.Template{Name: "template.test.layout." + util.RandomAlphaNumericString(6), Extra: extra}
	tmpl.TenantID, tmpl.PartitionID = wrapTenant, wrapPartition
	require.NoError(t, e.templateRepo.Create(e.ctx, tmpl))
	for kind, body := range bodies {
		td := &models.TemplateData{TemplateID: tmpl.GetID(), LanguageID: wrapLanguage, Type: kind, Detail: body,
			Subject: "Hello {{.name}}"}
		td.TenantID, td.PartitionID = wrapTenant, wrapPartition
		require.NoError(t, e.dataRepo.Create(e.ctx, td))
	}
	return tmpl
}

func (e wrapEnv) render(t *testing.T, tmpl *models.Template, kind string) map[string]string {
	n := &models.Notification{TemplateID: tmpl.GetID(), LanguageID: wrapLanguage, NotificationType: kind,
		Payload: data.JSONMap{"name": "Ann & Bob"}}
	n.TenantID, n.PartitionID = wrapTenant, wrapPartition
	out, err := e.event.formatOutboundNotification(e.ctx, util.Log(e.ctx), n, nil)
	require.NoError(t, err)
	return out
}

func (e wrapEnv) saveLayout(t *testing.T, l templating.Layout) {
	brand := data.JSONMap{"name": l.Brand.Name}
	row := &models.EmailLayout{LayoutVersion: 1, Action: models.LayoutActionSaved,
		VersionKey: models.EmailLayoutVersionKey(wrapTenant, wrapPartition, 1),
		HTML:       l.HTML, TextHeader: l.TextHeader, TextFooter: l.TextFooter, Brand: brand}
	row.TenantID, row.PartitionID = wrapTenant, wrapPartition
	require.NoError(t, e.layoutRepo.Append(repository.SystemScope(e.ctx, "test"), row))
	e.event.layouts.Invalidate(e.ctx, wrapTenant)
}

var contentBodies = map[string]string{
	models.MessageBodyHTMLKey: `<p>Hi {{.name}}</p>`,
	models.MessageBodyTextKey: `Hi {{.name}}`,
}

func (s *NotificationOutQueueTestSuite) Test_Layout_DefaultWrapsContentBodies() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.wrapEnv(t, dep)
		out := e.render(t, e.template(t, nil, contentBodies), models.RouteTypeEmailForm)

		want, err := templating.WrapHTML(templating.DefaultLayout(), `<p>Hi Ann &amp; Bob</p>`, "Hello Ann & Bob")
		require.NoError(t, err)
		require.Equal(t, want, out[models.MessageBodyHTMLKey])
		require.Contains(t, out[models.MessageBodyHTMLKey], "<title>Hello Ann &amp; Bob</title>")
		require.Equal(t, "Hi Ann & Bob", out[models.MessageBodyTextKey], "the default layout has no text header or footer")
		require.Equal(t, "Hello Ann & Bob", out[models.ExtraKeySubject])
	})
}

// With the built-in layout off and no layout set, a template sends exactly as before.
func (s *NotificationOutQueueTestSuite) Test_Layout_NoLayoutSendsIdentically() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.wrapEnv(t, dep, layouts.WithDefaultLayout(false))
		tmpl := e.template(t, nil, contentBodies)
		out := e.render(t, tmpl, models.RouteTypeEmailForm)

		e.event.layouts = nil // the handler before layouts existed
		before := e.render(t, tmpl, models.RouteTypeEmailForm)
		require.Equal(t, before, out)
		require.Equal(t, `<p>Hi Ann &amp; Bob</p>`, out[models.MessageBodyHTMLKey])
	})
}

func (s *NotificationOutQueueTestSuite) Test_Layout_PartitionLayoutWrapsEmailOnly() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.wrapEnv(t, dep)
		e.saveLayout(t, templating.Layout{
			HTML:       `<html><body><b>{{.Brand.Name}}</b>{{.Content}}</body></html>`,
			TextHeader: "{{.Brand.Name}}", TextFooter: "-- sent by {{.Brand.Name}}",
			Brand: templating.Brand{Name: "Acme"},
		})
		tmpl := e.template(t, nil, map[string]string{
			models.MessageBodyHTMLKey: `<p>Hi {{.name}}</p>`,
			models.MessageBodyTextKey: `Hi {{.name}}`,
			models.RouteTypeSMSForm:   `SMS {{.name}}`,
		})

		out := e.render(t, tmpl, models.RouteTypeEmailForm)
		require.Equal(t, `<html><body><b>Acme</b><p>Hi Ann &amp; Bob</p></body></html>`, out[models.MessageBodyHTMLKey])
		require.Equal(t, "Acme\n\nHi Ann & Bob\n\n-- sent by Acme", out[models.MessageBodyTextKey])
		require.Equal(t, "SMS Ann & Bob", out[models.RouteTypeSMSForm])

		// An SMS of the same template is not touched: no header or footer on its text.
		out = e.render(t, tmpl, models.RouteTypeSMSForm)
		require.Equal(t, "Hi Ann & Bob", out[models.MessageBodyTextKey])
		require.Equal(t, "SMS Ann & Bob", out[models.RouteTypeSMSForm])
	})
}

func (s *NotificationOutQueueTestSuite) Test_Layout_FullDocumentsAndOptOutAreNotWrapped() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.wrapEnv(t, dep)
		e.saveLayout(t, templating.Layout{HTML: `<div>{{.Content}}</div>`, TextFooter: "footer"})

		full := e.template(t, nil, map[string]string{
			models.MessageBodyHTMLKey: `<!DOCTYPE html><html><head><style>p{}</style></head><body><p>Hi {{.name}}</p></body></html>`,
			models.MessageBodyTextKey: `Hi {{.name}}`,
		})
		out := e.render(t, full, models.RouteTypeEmailForm)
		require.Equal(t, `<!DOCTYPE html><html><head><style>p{}</style></head><body><p>Hi Ann &amp; Bob</p></body></html>`,
			out[models.MessageBodyHTMLKey])
		require.Equal(t, "Hi Ann & Bob", out[models.MessageBodyTextKey], "a full-document template keeps its text as is")
		// Rendered again (logged once), still unchanged.
		require.Equal(t, out, e.render(t, full, models.RouteTypeEmailForm))

		optOut := e.template(t, data.JSONMap{LayoutOptOutKey: "None"}, contentBodies)
		out = e.render(t, optOut, models.RouteTypeEmailForm)
		require.Equal(t, `<p>Hi Ann &amp; Bob</p>`, out[models.MessageBodyHTMLKey])
		require.Equal(t, "Hi Ann & Bob", out[models.MessageBodyTextKey])

		wrapped := e.render(t, e.template(t, nil, contentBodies), models.RouteTypeEmailForm)
		require.Equal(t, `<div><p>Hi Ann &amp; Bob</p></div>`, wrapped[models.MessageBodyHTMLKey])
		require.Equal(t, "Hi Ann & Bob\n\nfooter", wrapped[models.MessageBodyTextKey])
	})
}

// A layout that cannot be resolved (tenancy or database unavailable) is retried, not
// failed: the error is errLayoutUnavailable.
func (s *NotificationOutQueueTestSuite) Test_Layout_UnavailableIsRetryable() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.wrapEnv(t, dep)
		e.event.layouts = layouts.NewResolver(e.layoutRepo, wrapPartitions{err: errors.New("tenancy down")})
		tmpl := e.template(t, nil, contentBodies)
		n := &models.Notification{TemplateID: tmpl.GetID(), LanguageID: wrapLanguage,
			NotificationType: models.RouteTypeEmailForm, Payload: data.JSONMap{"name": "x"}}
		n.TenantID, n.PartitionID = wrapTenant, wrapPartition
		_, err := e.event.formatOutboundNotification(e.ctx, util.Log(e.ctx), n, nil)
		require.ErrorIs(t, err, errLayoutUnavailable)
	})
}

// A notification on another channel never resolves a layout, so it neither waits
// for nor fails on the tenancy service, and its html body is left as rendered.
func (s *NotificationOutQueueTestSuite) Test_Layout_NonEmailDoesNotResolve() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.wrapEnv(t, dep)
		e.event.layouts = layouts.NewResolver(e.layoutRepo, wrapPartitions{err: errors.New("tenancy down")})
		tmpl := e.template(t, nil, contentBodies)
		for _, kind := range []string{models.RouteTypeSMSForm, models.RouteTypeWhatsAppForm, "push"} {
			n := &models.Notification{TemplateID: tmpl.GetID(), LanguageID: wrapLanguage,
				NotificationType: kind, Payload: data.JSONMap{"name": "x"}}
			n.TenantID, n.PartitionID = wrapTenant, wrapPartition
			out, err := e.event.formatOutboundNotification(e.ctx, util.Log(e.ctx), n, nil)
			if kind == models.RouteTypeWhatsAppForm {
				// WhatsApp needs its own template definition; what matters is that the
				// layout was not the reason it failed.
				require.NotErrorIs(t, err, errLayoutUnavailable, kind)
				continue
			}
			require.NoError(t, err, kind)
			require.Equal(t, `<p>Hi x</p>`, out[models.MessageBodyHTMLKey], kind)
			require.Equal(t, "Hi x", out[models.MessageBodyTextKey], kind)
		}
	})
}

// EMAIL_LAYOUT_DEFAULT_ENABLED=false turns off the built-in layout only: a
// partition's own layout still wraps its emails.
func (s *NotificationOutQueueTestSuite) Test_Layout_DefaultOffStillAppliesPartitionLayout() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		e := s.wrapEnv(t, dep, layouts.WithDefaultLayout(false))
		e.saveLayout(t, templating.Layout{HTML: `<div>{{.Content}}</div>`, TextFooter: "footer"})
		out := e.render(t, e.template(t, nil, contentBodies), models.RouteTypeEmailForm)
		require.Equal(t, `<div><p>Hi Ann &amp; Bob</p></div>`, out[models.MessageBodyHTMLKey])
		require.Equal(t, "Hi Ann & Bob\n\nfooter", out[models.MessageBodyTextKey])
	})
}
