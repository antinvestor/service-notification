package repository

import (
	"context"
	"fmt"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/workerpool"
	"gorm.io/gorm/clause"
)

// OptOuts maps a contact id to the channels it opted out of, with the opt-out record.
type OptOuts map[string]map[string]*models.ContactOptOut

// Has reports whether contactID opted out of channel.
func (o OptOuts) Has(contactID, channel string) bool {
	return contactID != "" && o[contactID][channel] != nil
}

// Get returns the opt-out of contactID on channel, or nil.
func (o OptOuts) Get(contactID, channel string) *models.ContactOptOut {
	if contactID == "" {
		return nil
	}
	return o[contactID][channel]
}

// OptOutRepository stores platform-wide channel opt-outs. Every method runs under the
// system scope: an opt-out recorded through one partition applies to all of them.
type OptOutRepository interface {
	datastore.BaseRepository[*models.ContactOptOut]
	// OptOut records the opt-out; recording it again is a no-op.
	OptOut(ctx context.Context, contactID, channel, keyword, notificationID string) error
	// OptIn removes the opt-out, if any.
	OptIn(ctx context.Context, contactID, channel string) error
	// OptedOut returns the opt-outs of the given contacts.
	OptedOut(ctx context.Context, contactIDs ...string) (OptOuts, error)
}

type optOutRepository struct {
	datastore.BaseRepository[*models.ContactOptOut]
}

// NewOptOutRepository builds the opt-out repository.
func NewOptOutRepository(ctx context.Context, dbPool pool.Pool, workMan workerpool.Manager) OptOutRepository {
	return &optOutRepository{
		BaseRepository: datastore.NewBaseRepository[*models.ContactOptOut](
			ctx, dbPool, workMan, func() *models.ContactOptOut { return &models.ContactOptOut{} },
		),
	}
}

func optOutScope(ctx context.Context) context.Context {
	return SystemScope(ctx, "platform-wide contact opt-outs")
}

func (repo *optOutRepository) OptOut(ctx context.Context, contactID, channel, keyword, notificationID string) error {
	row := &models.ContactOptOut{ContactID: contactID, Channel: channel, Keyword: keyword, NotificationID: notificationID}
	row.GenID(ctx)
	err := repo.Pool().DB(optOutScope(ctx), false).
		Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "contact_id"}, {Name: "channel"}}, DoNothing: true}).
		Create(row).Error
	if err != nil {
		return fmt.Errorf("record opt-out: %w", err)
	}
	return nil
}

func (repo *optOutRepository) OptIn(ctx context.Context, contactID, channel string) error {
	// Hard delete: the (contact, channel) key must be free for a later opt-out.
	err := repo.Pool().DB(optOutScope(ctx), false).Unscoped().
		Where("contact_id = ? AND channel = ?", contactID, channel).
		Delete(&models.ContactOptOut{}).Error
	if err != nil {
		return fmt.Errorf("remove opt-out: %w", err)
	}
	return nil
}

func (repo *optOutRepository) OptedOut(ctx context.Context, contactIDs ...string) (OptOuts, error) {
	ids := make([]string, 0, len(contactIDs))
	for _, id := range contactIDs {
		if id != "" {
			ids = append(ids, id)
		}
	}
	result := OptOuts{}
	if len(ids) == 0 {
		return result, nil
	}
	var rows []*models.ContactOptOut
	// The primary, not a replica: a send right after a STOP must see it.
	if err := repo.Pool().DB(optOutScope(ctx), false).Where("contact_id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("read opt-outs: %w", err)
	}
	for _, row := range rows {
		if result[row.ContactID] == nil {
			result[row.ContactID] = map[string]*models.ContactOptOut{}
		}
		result[row.ContactID][row.Channel] = row
	}
	return result, nil
}
