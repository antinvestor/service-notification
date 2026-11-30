package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/workerpool"
	"gorm.io/gorm"
)

// ErrLayoutVersionTaken is returned when another change wrote the same layout version
// first.
var ErrLayoutVersionTaken = errors.New("layout version already written")

// LayoutRepository stores email layout versions. Every method names the partition it
// reads or writes explicitly; callers choose the database scope: the caller's own
// partition for its layout API, the system scope when resolving the layout a
// notification is sent with.
type LayoutRepository interface {
	// Latest returns the partition's highest version (possibly a delete marker), or nil.
	Latest(ctx context.Context, owner TemplateOwner) (*models.EmailLayout, error)
	// LatestIn returns the highest version of each of the tenant's partitions that has
	// one, keyed by partition id.
	LatestIn(ctx context.Context, tenantID string, partitionIDs []string) (map[string]*models.EmailLayout, error)
	// Version returns one version of the partition's layout, or gorm.ErrRecordNotFound.
	Version(ctx context.Context, owner TemplateOwner, version int) (*models.EmailLayout, error)
	// Versions returns the partition's versions, newest first.
	Versions(ctx context.Context, owner TemplateOwner, limit int) ([]*models.EmailLayout, error)
	// Append writes a new version. It returns ErrLayoutVersionTaken when the version
	// exists already.
	Append(ctx context.Context, layout *models.EmailLayout) error
}

type layoutRepository struct {
	datastore.BaseRepository[*models.EmailLayout]
}

// NewLayoutRepository creates the email layout repository.
func NewLayoutRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) LayoutRepository {
	return &layoutRepository{
		BaseRepository: datastore.NewBaseRepository[*models.EmailLayout](
			ctx, dbPool, workMan, func() *models.EmailLayout { return &models.EmailLayout{} },
		),
	}
}

func (r *layoutRepository) owned(ctx context.Context, owner TemplateOwner) *gorm.DB {
	return r.Pool().DB(ctx, true).Where("tenant_id = ? AND partition_id = ?", owner.TenantID, owner.PartitionID)
}

func (r *layoutRepository) Latest(ctx context.Context, owner TemplateOwner) (*models.EmailLayout, error) {
	var rows []*models.EmailLayout
	if err := r.owned(ctx, owner).Order("layout_version DESC").Limit(1).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("latest email layout: %w", err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	return rows[0], nil
}

func (r *layoutRepository) LatestIn(ctx context.Context, tenantID string, partitionIDs []string) (
	map[string]*models.EmailLayout, error) {
	out := map[string]*models.EmailLayout{}
	if tenantID == "" || len(partitionIDs) == 0 {
		return out, nil
	}
	var rows []*models.EmailLayout
	err := r.Pool().DB(ctx, true).
		Raw(`SELECT DISTINCT ON (partition_id) * FROM email_layouts
			WHERE tenant_id = ? AND partition_id IN ? AND deleted_at IS NULL
			ORDER BY partition_id, layout_version DESC`, tenantID, partitionIDs).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("latest email layouts: %w", err)
	}
	for _, row := range rows {
		out[row.PartitionID] = row
	}
	return out, nil
}

func (r *layoutRepository) Version(ctx context.Context, owner TemplateOwner, version int) (*models.EmailLayout, error) {
	row := &models.EmailLayout{}
	if err := r.owned(ctx, owner).Where("layout_version = ?", version).First(row).Error; err != nil {
		return nil, err
	}
	return row, nil
}

func (r *layoutRepository) Versions(ctx context.Context, owner TemplateOwner, limit int) ([]*models.EmailLayout, error) {
	var rows []*models.EmailLayout
	if err := r.owned(ctx, owner).Order("layout_version DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("email layout versions: %w", err)
	}
	return rows, nil
}

func (r *layoutRepository) Append(ctx context.Context, layout *models.EmailLayout) error {
	err := r.Create(ctx, layout)
	if data.ErrorIsDuplicateKey(err) {
		return ErrLayoutVersionTaken
	}
	return err
}
