package repository

import (
	"context"
	"fmt"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/workerpool"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TemplateRepository interface {
	datastore.BaseRepository[*models.Template]
	// GetByName returns the template with the given name within the caller's tenancy.
	// Returns gorm.ErrRecordNotFound when no such template exists.
	GetByName(ctx context.Context, name string) (*models.Template, error)
	// IDsByName returns the ids of every template with one of the names, in every
	// partition. It bypasses tenancy: callers use it to recognise templates, never to
	// return their content.
	IDsByName(ctx context.Context, names ...string) ([]string, error)
	// GetByNameIn returns the oldest template with the given name owned by exactly
	// owner's tenant and partition, whatever the caller's own tenancy. Returns
	// gorm.ErrRecordNotFound when that partition has no such template.
	GetByNameIn(ctx context.Context, name string, owner TemplateOwner) (*models.Template, error)
}

// Platform root tenancy: templates registered there are the shared defaults every
// partition falls back to.
const (
	PlatformRootTenantID    = "c2f4j7au6s7f91uqnojg"
	PlatformRootPartitionID = "c2f4j7au6s7f91uqnokg"
)

// PlatformRootTemplates is the default root partition for templates.
func PlatformRootTemplates() TemplateOwner {
	return TemplateOwner{TenantID: PlatformRootTenantID, PartitionID: PlatformRootPartitionID}
}

// TemplateOwner is the tenant and partition a template row belongs to.
type TemplateOwner struct {
	TenantID    string
	PartitionID string
}

// Valid reports whether both the tenant and the partition are set.
func (o TemplateOwner) Valid() bool {
	return o.TenantID != "" && o.PartitionID != ""
}

// TemplatesVisibleTo is the search predicate for the templates a caller in owner's
// partition sees: its own, plus the root partition's templates whose name the
// caller's partition does not define (its own copy shadows the root copy). Run it
// under SystemScope: row-level security would hide the root rows.
func TemplatesVisibleTo(owner, root TemplateOwner) clause.Expression {
	if owner == root {
		return gorm.Expr("(templates.tenant_id = ? AND templates.partition_id = ?)", owner.TenantID, owner.PartitionID)
	}
	return gorm.Expr(`((templates.tenant_id = ? AND templates.partition_id = ?)
		OR (templates.tenant_id = ? AND templates.partition_id = ? AND templates.name NOT IN (
			SELECT own.name FROM templates own
			WHERE own.tenant_id = ? AND own.partition_id = ? AND own.deleted_at IS NULL)))`,
		owner.TenantID, owner.PartitionID, root.TenantID, root.PartitionID, owner.TenantID, owner.PartitionID)
}

type templateRepository struct {
	datastore.BaseRepository[*models.Template]
}

func NewTemplateRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) TemplateRepository {
	return &templateRepository{
		BaseRepository: datastore.NewBaseRepository[*models.Template](
			ctx, dbPool, workMan, func() *models.Template { return &models.Template{} },
		),
	}
}

func (tr *templateRepository) GetByName(ctx context.Context, name string) (*models.Template, error) {
	template := models.Template{}

	// Oldest row wins so that any legacy duplicates resolve to a stable template id.
	err := tr.Pool().DB(ctx, true).Order("created_at ASC").First(&template, "name = ?", name).Error
	if err != nil {
		return nil, err
	}
	return &template, nil
}

func (tr *templateRepository) IDsByName(ctx context.Context, names ...string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	var ids []string
	err := tr.Pool().DB(SystemScope(ctx, "recognise templates by name"), true).
		Model(&models.Template{}).Where("name IN ?", names).Pluck("id", &ids).Error
	if err != nil {
		return nil, fmt.Errorf("template ids by name: %w", err)
	}
	return ids, nil
}

func (tr *templateRepository) GetByNameIn(ctx context.Context, name string, owner TemplateOwner) (*models.Template, error) {
	template := models.Template{}
	// The partition is named explicitly, so the read must not also be filtered by the
	// caller's own tenancy (a fallback to the root partition crosses it).
	err := tr.Pool().DB(SystemScope(ctx, "resolve template by name in a partition"), true).
		Where("name = ? AND tenant_id = ? AND partition_id = ?", name, owner.TenantID, owner.PartitionID).
		Order("created_at ASC").First(&template).Error
	if err != nil {
		return nil, err
	}
	return &template, nil
}
