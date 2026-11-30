package repository

import (
	"context"
	"fmt"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/workerpool"
)

type TemplateDataRepository interface {
	datastore.BaseRepository[*models.TemplateData]
	GetByTemplateID(ctx context.Context, templateId ...string) ([]*models.TemplateData, error)
	GetByTemplateIDAndLanguage(ctx context.Context, languageId string, templateId ...string) ([]*models.TemplateData, error)
	// GetByTemplateIDAndLanguageCode is GetByTemplateIDAndLanguage matching the language
	// by code: language rows are per partition, so a template from another partition
	// carries that partition's language ids.
	GetByTemplateIDAndLanguageCode(ctx context.Context, languageCode string, templateId ...string) ([]*models.TemplateData, error)
	// GetByTemplateLanguageAndType returns the single data row for a (template, language, channel type).
	// Returns gorm.ErrRecordNotFound when it does not exist.
	GetByTemplateLanguageAndType(ctx context.Context, templateId, languageId, dataType string) (*models.TemplateData, error)
	// ListBodiesByType returns every stored body of one type across all partitions,
	// with its template's name, ordered by id. It is for process-local checks.
	ListBodiesByType(ctx context.Context, dataType string) ([]TemplateBody, error)
}

// TemplateBody is one stored template body with the identifiers needed to report on it.
type TemplateBody struct {
	ID           string
	TemplateID   string
	TemplateName string
	LanguageID   string
	TenantID     string
	PartitionID  string
	Detail       string
}

type templateDataRepository struct {
	datastore.BaseRepository[*models.TemplateData]
}

func NewTemplateDataRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) TemplateDataRepository {
	return &templateDataRepository{
		BaseRepository: datastore.NewBaseRepository[*models.TemplateData](
			ctx, dbPool, workMan, func() *models.TemplateData { return &models.TemplateData{} },
		),
	}
}

func (tr *templateDataRepository) GetByTemplateID(ctx context.Context, templateId ...string) ([]*models.TemplateData, error) {
	var templateDataList []*models.TemplateData
	err := tr.Pool().DB(ctx, true).Where("template_id IN ?", templateId).Find(&templateDataList).Error
	if err != nil {
		return nil, err
	}
	return templateDataList, nil
}

func (tr *templateDataRepository) GetByTemplateIDAndLanguage(ctx context.Context, languageId string, templateId ...string) ([]*models.TemplateData, error) {
	var templateDataList []*models.TemplateData
	err := tr.Pool().DB(ctx, true).Where("language_id = ? AND template_id IN ?", languageId, templateId).Find(&templateDataList).Error
	if err != nil {
		return nil, err
	}
	return templateDataList, nil
}

func (tr *templateDataRepository) GetByTemplateIDAndLanguageCode(ctx context.Context, languageCode string, templateId ...string) ([]*models.TemplateData, error) {
	var templateDataList []*models.TemplateData
	err := tr.Pool().DB(ctx, true).
		Joins("JOIN languages ON languages.id = template_data.language_id AND languages.deleted_at IS NULL").
		Where("languages.code = ? AND template_data.template_id IN ?", languageCode, templateId).
		Order("template_data.id").
		Find(&templateDataList).Error
	if err != nil {
		return nil, err
	}
	return templateDataList, nil
}

func (tr *templateDataRepository) GetByTemplateLanguageAndType(ctx context.Context, templateId, languageId, dataType string) (*models.TemplateData, error) {
	templateData := models.TemplateData{}
	err := tr.Pool().DB(ctx, true).
		Order("modified_at DESC").
		First(&templateData, "template_id = ? AND language_id = ? AND type = ?", templateId, languageId, dataType).Error
	if err != nil {
		return nil, err
	}
	return &templateData, nil
}

func (tr *templateDataRepository) ListBodiesByType(ctx context.Context, dataType string) ([]TemplateBody, error) {
	var bodies []TemplateBody
	err := tr.Pool().DB(SystemScope(ctx, "check stored template bodies"), true).
		Table("template_data AS td").
		Select("td.id, td.template_id, t.name AS template_name, td.language_id, td.tenant_id, td.partition_id, td.detail").
		Joins("LEFT JOIN templates t ON t.id = td.template_id AND t.deleted_at IS NULL").
		Where("td.type = ? AND td.deleted_at IS NULL", dataType).
		Order("td.id").
		Scan(&bodies).Error
	if err != nil {
		return nil, fmt.Errorf("list %s template bodies: %w", dataType, err)
	}
	return bodies, nil
}
