package business_test

import (
	"testing"

	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/tests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// TemplateCheckSuite runs the stored html template check as deployed: the runtime
// role is subject to row-level security and the templates sit in two partitions.
type TemplateCheckSuite struct {
	tests.BaseTestSuite
}

func TestTemplateCheckSuite(t *testing.T) {
	suite.Run(t, new(TemplateCheckSuite))
}

func (s *TemplateCheckSuite) Test_CheckStoredHTMLTemplates_ReportsOnlyFailingHTMLBodiesInEveryPartition() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, res, _ := s.CreateRestrictedService(t, dep)
		const lang = "9bsv0s23l8og00vgjqa0"

		seed := func(partition, name, dataType, detail string) *models.TemplateData {
			pctx := s.WithAuthClaims(ctx, scopeTenant, partition, "seeder-"+util.IDString())
			tmpl := &models.Template{Name: name}
			require.NoError(t, res.TemplateRepo.Create(pctx, tmpl))
			td := &models.TemplateData{TemplateID: tmpl.GetID(), LanguageID: lang, Type: dataType, Detail: detail}
			require.NoError(t, res.TemplateDataRepo.Create(pctx, td))
			return td
		}

		seed(scopePartition1, "template.test.check.good", models.MessageBodyHTMLKey,
			`<p>Hi {{.name}}</p><a href="{{.url}}">open</a><div>{{.report_html}}</div>`)
		bad := seed(scopePartition2, "template.test.check.bad", models.MessageBodyHTMLKey,
			`<a href="{{.url}}>open</a>`)
		// The same broken markup in a text body is fine: text bodies are not HTML.
		seed(scopePartition2, "template.test.check.text", models.MessageBodyTextKey, `<a href="{{.url}}>open</a>`)

		checked, problems, err := business.CheckStoredHTMLTemplates(ctx, res.TemplateDataRepo)
		require.NoError(t, err)
		require.Equal(t, 2, checked, "both html bodies are checked across partitions, the text body is not")
		require.Len(t, problems, 1)
		got := problems[0]
		require.Equal(t, bad.GetID(), got.Body.ID)
		require.Equal(t, bad.TemplateID, got.Body.TemplateID)
		require.Equal(t, "template.test.check.bad", got.Body.TemplateName)
		require.Equal(t, lang, got.Body.LanguageID)
		require.Equal(t, scopePartition2, got.Body.PartitionID)
		require.Error(t, got.Err)

		// The setup step only logs: it must not panic or fail on bad bodies.
		business.ReportStoredHTMLTemplates(ctx, res.TemplateDataRepo)
	})
}
