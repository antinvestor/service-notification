package business

import (
	"context"
	"fmt"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/pkg/templating"
	"github.com/pitabwire/util"
)

// HTMLTemplateProblem is a stored html body that html/template cannot render.
type HTMLTemplateProblem struct {
	Body repository.TemplateBody
	Err  error
}

// CheckStoredHTMLTemplates re-validates every stored html body the way template
// registration does (parse, then escape against an empty payload) and returns
// the bodies that fail.
func CheckStoredHTMLTemplates(ctx context.Context, repo repository.TemplateDataRepository) (int, []HTMLTemplateProblem, error) {
	bodies, err := repo.ListBodiesByType(ctx, models.MessageBodyHTMLKey)
	if err != nil {
		return 0, nil, fmt.Errorf("check stored html templates: %w", err)
	}
	var problems []HTMLTemplateProblem
	for _, body := range bodies {
		if checkErr := templating.CheckHTML(body.Detail); checkErr != nil {
			problems = append(problems, HTMLTemplateProblem{Body: body, Err: checkErr})
		}
	}
	return len(bodies), problems, nil
}

// ReportStoredHTMLTemplates logs every stored html body that would fail to render.
// It never fails: the check is advisory and must not block setup or startup.
func ReportStoredHTMLTemplates(ctx context.Context, repo repository.TemplateDataRepository) {
	log := util.Log(ctx)
	checked, problems, err := CheckStoredHTMLTemplates(ctx, repo)
	if err != nil {
		log.WithError(err).Error("could not check stored html templates")
		return
	}
	for _, p := range problems {
		log.WithError(p.Err).WithFields(map[string]any{
			"template_name":    p.Body.TemplateName,
			"template_id":      p.Body.TemplateID,
			"template_data_id": p.Body.ID,
			"language_id":      p.Body.LanguageID,
			"tenant_id":        p.Body.TenantID,
			"partition_id":     p.Body.PartitionID,
		}).Warn("stored html template fails html/template validation and will not render")
	}
	log.WithFields(map[string]any{"checked": checked, "failing": len(problems)}).Info("checked stored html templates")
}
