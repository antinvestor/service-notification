package events

import (
	"context"
	"testing"

	aconfig "github.com/antinvestor/service-notification/apps/default/config"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	internaltests "github.com/antinvestor/service-notification/pkg/tests"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type NotificationOutQueueTestSuite struct {
	internaltests.BaseTestSuite
}

func (s *NotificationOutQueueTestSuite) SetupSuite() {
	s.BaseTestSuite.SetupSuite()
}

func TestNotificationOutQueueSuite(t *testing.T) {
	suite.Run(t, new(NotificationOutQueueTestSuite))
}

func (s *NotificationOutQueueTestSuite) createService(t *testing.T, depOpts *definition.DependencyOption) (context.Context, repository.TemplateDataRepository) {
	ctx := t.Context()
	cfg, err := config.FromEnv[aconfig.NotificationConfig]()
	require.NoError(t, err)

	cfg.LogLevel = "debug"
	cfg.DatabaseMigrate = true
	cfg.DatabaseTraceQueries = false
	cfg.RunServiceSecurely = false
	cfg.ServerPort = ""

	res := depOpts.ByIsDatabase(ctx)
	testDS, cleanup, err0 := res.GetRandomisedDS(ctx, depOpts.Prefix())
	require.NoError(t, err0)

	t.Cleanup(func() {
		cleanup(ctx)
	})

	cfg.DatabasePrimaryURL = []string{testDS.String()}
	cfg.DatabaseReplicaURL = []string{testDS.String()}

	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithConfig(&cfg),
		frame.WithDatastore(),
		frametests.WithNoopDriver())
	t.Cleanup(func() { internaltests.StopWhenIdle(svc) })

	workMan := svc.WorkManager()
	dbPool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)

	svc.Init(ctx)

	templateDataRepo := repository.NewTemplateDataRepository(ctx, dbPool, workMan)

	err = repository.Migrate(ctx, svc.DatastoreManager(), "../../migrations/0001")
	require.NoError(t, err)

	err = svc.Run(ctx, "")
	require.NoError(t, err)

	return ctx, templateDataRepo
}

func (s *NotificationOutQueueTestSuite) Test_formatOutboundNotification_TemplateDataLookupAndRender() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, templateDataRepo, templateRepo := s.createServiceWithTemplates(t, dep)

		n := &models.Notification{
			TemplateID: "9bsv0s23l8og00vgjq90",
			LanguageID: "9bsv0s23l8og00vgjqa0",
			Payload: data.JSONMap{
				"code":       "1234",
				"expiryDate": "tomorrow",
			},
		}

		event := &NotificationOutQueue{
			templateDataRepo: templateDataRepo,
			templateRepo:     templateRepo,
			languageRepo:     s.languageRepo(ctx),
		}

		messageMap, err := event.formatOutboundNotification(ctx, util.Log(ctx), n, make(map[string]string))
		require.NoError(t, err)
		require.NotEmpty(t, messageMap)
		require.Equal(t, "Your contact verification code is : 1234 and will expire at tomorrow", messageMap["text"])
	})
}

func (s *NotificationOutQueueTestSuite) Test_formatOutboundNotification_WhatsAppTemplateExtra() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, templateDataRepo, templateRepo := s.createServiceWithTemplates(t, dep)

		tmpl := &models.Template{Name: "template.test.whatsapp.otp", Extra: data.JSONMap{
			"whatsapp": map[string]any{"name": "otp_code", "language": "en_US", "params": []any{"code"}},
		}}
		require.NoError(t, templateRepo.Create(ctx, tmpl))
		require.NoError(t, templateDataRepo.Create(ctx, &models.TemplateData{
			TemplateID: tmpl.GetID(), LanguageID: "9bsv0s23l8og00vgjqa0", Type: models.RouteTypeWhatsAppForm,
			Detail: "Code {{.code}}", Subject: "Code for {{.code}}",
		}))

		event := &NotificationOutQueue{templateDataRepo: templateDataRepo, templateRepo: templateRepo,
			languageRepo: s.languageRepo(ctx)}

		n := &models.Notification{TemplateID: tmpl.GetID(), LanguageID: "9bsv0s23l8og00vgjqa0",
			NotificationType: models.RouteTypeWhatsAppForm, Payload: data.JSONMap{"code": "9876"}}
		messageMap, err := event.formatOutboundNotification(ctx, util.Log(ctx), n, nil)
		require.NoError(t, err)
		require.Equal(t, "Code 9876", messageMap[models.RouteTypeWhatsAppForm])
		require.Equal(t, "Code for 9876", messageMap[models.ExtraKeySubject])
		require.JSONEq(t, `{"name":"otp_code","language":"en_US","params":["code"]}`, messageMap[models.ExtraKeyWhatsAppTemplate])

		// SMS on the same template carries no WhatsApp definition.
		n.NotificationType = models.RouteTypeSMSForm
		messageMap, err = event.formatOutboundNotification(ctx, util.Log(ctx), n, nil)
		require.NoError(t, err)
		require.NotContains(t, messageMap, models.ExtraKeyWhatsAppTemplate)

		// A pre-rendered message short-circuits templating.
		n.Message = "prerendered"
		messageMap, err = event.formatOutboundNotification(ctx, util.Log(ctx), n, nil)
		require.NoError(t, err)
		require.Equal(t, "prerendered", messageMap[models.MessageBodyDefaultKey])

		// Missing template content is an error, not an empty message.
		n.Message = ""
		n.LanguageID = "no-such-language"
		_, err = event.formatOutboundNotification(ctx, util.Log(ctx), n, nil)
		require.ErrorContains(t, err, "no content")
	})
}

func (s *NotificationOutQueueTestSuite) languageRepo(ctx context.Context) repository.LanguageRepository {
	svc := frame.FromContext(ctx)
	return repository.NewLanguageRepository(ctx, svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName), svc.WorkManager())
}

func (s *NotificationOutQueueTestSuite) createServiceWithTemplates(t *testing.T, depOpts *definition.DependencyOption) (context.Context, repository.TemplateDataRepository, repository.TemplateRepository) {
	ctx, templateDataRepo := s.createService(t, depOpts)
	svc := frame.FromContext(ctx)
	dbPool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	return ctx, templateDataRepo, repository.NewTemplateRepository(ctx, dbPool, svc.WorkManager())
}

func (s *NotificationOutQueueTestSuite) Test_formatOutboundNotification_EscapesPayloadInHTMLBodyOnly() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, templateDataRepo, templateRepo := s.createServiceWithTemplates(t, dep)

		tmpl := &models.Template{Name: "template.test.workspace.invite"}
		require.NoError(t, templateRepo.Create(ctx, tmpl))
		const lang = "9bsv0s23l8og00vgjqa0"
		require.NoError(t, templateDataRepo.Create(ctx, &models.TemplateData{
			TemplateID: tmpl.GetID(), LanguageID: lang, Type: models.MessageBodyHTMLKey,
			Detail:  `<p>Join <b>{{.company}}</b></p><a href="{{.link}}">Accept</a>`,
			Subject: "Invite to {{.company}}",
		}))
		require.NoError(t, templateDataRepo.Create(ctx, &models.TemplateData{
			TemplateID: tmpl.GetID(), LanguageID: lang, Type: models.MessageBodyTextKey,
			Detail: "Join {{.company}}: {{.link}}",
		}))

		event := &NotificationOutQueue{templateDataRepo: templateDataRepo, templateRepo: templateRepo,
			languageRepo: s.languageRepo(ctx)}
		n := &models.Notification{TemplateID: tmpl.GetID(), LanguageID: lang,
			NotificationType: models.RouteTypeEmailForm, Payload: data.JSONMap{
				"company": `<a href="https://evil">Acme & Co</a>`,
				"link":    "javascript:alert(1)",
			}}

		messageMap, err := event.formatOutboundNotification(ctx, util.Log(ctx), n, nil)
		require.NoError(t, err)
		require.Equal(t,
			`<p>Join <b>&lt;a href=&#34;https://evil&#34;&gt;Acme &amp; Co&lt;/a&gt;</b></p><a href="#ZgotmplZ">Accept</a>`,
			messageMap[models.MessageBodyHTMLKey])
		require.Equal(t, `Join <a href="https://evil">Acme & Co</a>: javascript:alert(1)`, messageMap[models.MessageBodyTextKey])
		require.Equal(t, `Invite to <a href="https://evil">Acme & Co</a>`, messageMap[models.ExtraKeySubject])
	})
}

// A send that falls back to the root partition's template carries the sender's own
// language row, while the template's bodies are stored against the root partition's
// row for the same code.
func (s *NotificationOutQueueTestSuite) Test_formatOutboundNotification_MatchesTemplateLanguageByCode() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, templateDataRepo, templateRepo := s.createServiceWithTemplates(t, dep)
		languageRepo := s.languageRepo(ctx)

		partitionEnglish := &models.Language{Name: "English (partition)", Code: "en"}
		partitionEnglish.TenantID = "d7tenantcccccccccccc"
		partitionEnglish.PartitionID = "d7partcccccccccccccc"
		require.NoError(t, languageRepo.Create(ctx, partitionEnglish))
		partitionSwahili := &models.Language{Name: "Swahili (partition)", Code: "sw"}
		require.NoError(t, languageRepo.Create(ctx, partitionSwahili))

		event := &NotificationOutQueue{templateDataRepo: templateDataRepo, templateRepo: templateRepo, languageRepo: languageRepo}

		cases := []struct {
			name       string
			languageID string
			want       string
			wantErr    string
		}{
			{name: "same language row", languageID: "9bsv0s23l8og00vgjqa0", want: "Your contact verification code is : 42 and will expire at noon"},
			{name: "another partition's row for the same code", languageID: partitionEnglish.GetID(), want: "Your contact verification code is : 42 and will expire at noon"},
			{name: "a language the template has no body for", languageID: partitionSwahili.GetID(), wantErr: "no content"},
			{name: "an unknown language row", languageID: "no-such-language", wantErr: "no content"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				n := &models.Notification{TemplateID: "9bsv0s23l8og00vgjq90", LanguageID: tc.languageID,
					Payload: data.JSONMap{"code": "42", "expiryDate": "noon"}}
				got, err := event.formatOutboundNotification(ctx, util.Log(ctx), n, nil)
				if tc.wantErr != "" {
					require.ErrorContains(t, err, tc.wantErr)
					return
				}
				require.NoError(t, err)
				require.Equal(t, tc.want, got[models.MessageBodyTextKey])
			})
		}
	})
}

// A notification renders only a template of its own partition or of the root
// partition; a template id that points at another partition is refused.
func (s *NotificationOutQueueTestSuite) Test_formatOutboundNotification_RefusesTemplatesOfOtherPartitions() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, templateDataRepo, templateRepo := s.createServiceWithTemplates(t, dep)
		const english = "9bsv0s23l8og00vgjqa0"

		partitionA := repository.TemplateOwner{TenantID: "d7tenantaaaaaaaaaaaa", PartitionID: "d7partaaaaaaaaaaaaaa"}
		partitionB := repository.TemplateOwner{TenantID: "d7tenantbbbbbbbbbbbb", PartitionID: "d7partbbbbbbbbbbbbbb"}
		sameTenantOtherPartition := repository.TemplateOwner{TenantID: partitionA.TenantID, PartitionID: "d7partaaaaaaaaaaaaa2"}

		seed := func(owner repository.TemplateOwner, body string) string {
			tmpl := &models.Template{Name: "template.test.guard." + util.RandomAlphaNumericString(6)}
			tmpl.TenantID, tmpl.PartitionID = owner.TenantID, owner.PartitionID
			require.NoError(t, templateRepo.Create(ctx, tmpl))
			td := &models.TemplateData{TemplateID: tmpl.GetID(), LanguageID: english, Type: models.MessageBodyTextKey, Detail: body}
			td.TenantID, td.PartitionID = owner.TenantID, owner.PartitionID
			require.NoError(t, templateDataRepo.Create(ctx, td))
			return tmpl.GetID()
		}

		event := &NotificationOutQueue{templateDataRepo: templateDataRepo, templateRepo: templateRepo,
			languageRepo: s.languageRepo(ctx), rootTemplates: repository.PlatformRootTemplates()}

		cases := []struct {
			name         string
			template     repository.TemplateOwner
			notification repository.TemplateOwner
			wantBody     string
		}{
			{name: "own partition renders", template: partitionA, notification: partitionA, wantBody: "own"},
			{name: "root partition renders", template: repository.PlatformRootTemplates(), notification: partitionA, wantBody: "root"},
			{name: "another tenant's partition is refused", template: partitionB, notification: partitionA},
			{name: "another partition of the same tenant is refused", template: sameTenantOtherPartition, notification: partitionA},
			{name: "a notification without tenancy is not checked", template: partitionB, wantBody: "other"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				body := tc.wantBody
				if body == "" {
					body = "must not render"
				}
				n := &models.Notification{TemplateID: seed(tc.template, body), LanguageID: english}
				n.TenantID, n.PartitionID = tc.notification.TenantID, tc.notification.PartitionID

				got, err := event.formatOutboundNotification(ctx, util.Log(ctx), n, nil)
				if tc.wantBody == "" {
					require.ErrorIs(t, err, errTemplateTenancy)
					require.Nil(t, got)
					return
				}
				require.NoError(t, err)
				require.Equal(t, tc.wantBody, got[models.MessageBodyTextKey])
			})
		}
	})
}
