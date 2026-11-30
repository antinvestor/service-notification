package repository

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	internaltests "github.com/antinvestor/service-notification/pkg/tests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// DataFixSuite runs the documented data fixes against a migrated database.
type DataFixSuite struct {
	internaltests.BaseTestSuite
}

func TestDataFixSuite(t *testing.T) {
	suite.Run(t, new(DataFixSuite))
}

// docs/datafix/template-data-tenancy.sql leaves every live body with its template's
// tenancy and at most one body per (template, type, language code), and is idempotent.
func (s *DataFixSuite) TestTemplateDataTenancyDataFix() {
	script, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "datafix", "template-data-tenancy.sql"))
	s.Require().NoError(err)

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, dbPool := migratedPool(t, dep)
		db := dbPool.DB(ctx, false)

		root := TemplateOwner{TenantID: PlatformRootTenantID, PartitionID: PlatformRootPartitionID}
		a := TemplateOwner{TenantID: "d7tenantaaaaaaaaaaaa", PartitionID: "d7partaaaaaaaaaaaaaa"}
		b := TemplateOwner{TenantID: "d7tenantbbbbbbbbbbbb", PartitionID: "d7partbbbbbbbbbbbbbb"}
		const rootEnglish = "9bsv0s23l8og00vgjqa0" // seeded in the root partition

		language := func(owner TemplateOwner, code string) string {
			l := &models.Language{Name: code + " " + owner.PartitionID, Code: code}
			l.GenID(ctx)
			l.TenantID, l.PartitionID = owner.TenantID, owner.PartitionID
			require.NoError(t, db.Create(l).Error)
			return l.GetID()
		}
		template := func(owner TemplateOwner, name string) string {
			tmpl := &models.Template{Name: name}
			tmpl.GenID(ctx)
			tmpl.TenantID, tmpl.PartitionID = owner.TenantID, owner.PartitionID
			require.NoError(t, db.Create(tmpl).Error)
			return tmpl.GetID()
		}
		modified := time.Now().Add(-time.Hour)
		body := func(owner TemplateOwner, templateID, languageID, dataType, detail string) string {
			td := &models.TemplateData{TemplateID: templateID, LanguageID: languageID, Type: dataType, Detail: detail}
			td.GenID(ctx)
			td.TenantID, td.PartitionID = owner.TenantID, owner.PartitionID
			require.NoError(t, db.Create(td).Error)
			modified = modified.Add(time.Minute)
			require.NoError(t, db.Exec("UPDATE template_data SET modified_at = ? WHERE id = ?", modified, td.GetID()).Error)
			return td.GetID()
		}

		aEnglish := language(a, "en")
		bEnglish := language(b, "en")
		aFrench := language(a, "fr")

		rootTemplate := template(root, "template.test.datafix.shared")
		aTemplate := template(a, "template.test.datafix.shared")

		keepText := body(root, rootTemplate, rootEnglish, "text", "root text")
		dupText := body(a, rootTemplate, aEnglish, "text", "A text")      // duplicates root's text/en: removed
		strayHTML := body(a, rootTemplate, rootEnglish, "html", "A html") // root language: retagged
		straySMS := body(a, rootTemplate, aEnglish, "sms", "A sms")       // repointed to root en, retagged
		olderEmail := body(a, rootTemplate, aEnglish, "email", "A email") // older of two strays: removed
		newerEmail := body(b, rootTemplate, bEnglish, "email", "B email") // newer: repointed, retagged
		strayFrench := body(a, rootTemplate, aFrench, "text", "A french") // root has no fr row: retagged only
		ownA := body(a, aTemplate, aEnglish, "text", "A's own copy")      // correct already: untouched

		run := func() {
			require.NoError(t, db.Exec(string(script)).Error)
		}
		run()

		type row struct {
			ID          string
			LanguageID  string
			Type        string
			Detail      string
			TenantID    string
			PartitionID string
			Deleted     bool
		}
		read := func() map[string]row {
			var rows []row
			require.NoError(t, db.Raw(`SELECT id, language_id, type, detail, tenant_id, partition_id,
				deleted_at IS NOT NULL AS deleted FROM template_data WHERE template_id IN (?, ?)`,
				rootTemplate, aTemplate).Scan(&rows).Error)
			out := map[string]row{}
			for _, r := range rows {
				out[r.ID] = r
			}
			return out
		}
		got := read()

		want := map[string]row{
			keepText:    {LanguageID: rootEnglish, Type: "text", Detail: "root text", TenantID: root.TenantID, PartitionID: root.PartitionID},
			dupText:     {LanguageID: aEnglish, Type: "text", Detail: "A text", TenantID: a.TenantID, PartitionID: a.PartitionID, Deleted: true},
			strayHTML:   {LanguageID: rootEnglish, Type: "html", Detail: "A html", TenantID: root.TenantID, PartitionID: root.PartitionID},
			straySMS:    {LanguageID: rootEnglish, Type: "sms", Detail: "A sms", TenantID: root.TenantID, PartitionID: root.PartitionID},
			olderEmail:  {LanguageID: aEnglish, Type: "email", Detail: "A email", TenantID: a.TenantID, PartitionID: a.PartitionID, Deleted: true},
			newerEmail:  {LanguageID: rootEnglish, Type: "email", Detail: "B email", TenantID: root.TenantID, PartitionID: root.PartitionID},
			strayFrench: {LanguageID: aFrench, Type: "text", Detail: "A french", TenantID: root.TenantID, PartitionID: root.PartitionID},
			ownA:        {LanguageID: aEnglish, Type: "text", Detail: "A's own copy", TenantID: a.TenantID, PartitionID: a.PartitionID},
		}
		require.Len(t, got, len(want))
		for id, w := range want {
			w.ID = id
			require.Equal(t, w, got[id], "row %s (%s %s)", id, w.Type, w.Detail)
		}

		var mismatched, duplicates int64
		require.NoError(t, db.Raw(`SELECT count(*) FROM template_data td JOIN templates t ON t.id = td.template_id
			WHERE td.deleted_at IS NULL AND (td.tenant_id, td.partition_id) IS DISTINCT FROM (t.tenant_id, t.partition_id)`).
			Scan(&mismatched).Error)
		require.Zero(t, mismatched, "every live body carries its template's tenancy")
		require.NoError(t, db.Raw(`SELECT count(*) FROM (
				SELECT td.template_id, td.type, l.code FROM template_data td JOIN languages l ON l.id = td.language_id
				WHERE td.deleted_at IS NULL GROUP BY 1, 2, 3 HAVING count(*) > 1) d`).Scan(&duplicates).Error)
		require.Zero(t, duplicates, "one live body per template, type and language code")

		run()
		require.Equal(t, got, read(), "a second run changes nothing")
	})
}
