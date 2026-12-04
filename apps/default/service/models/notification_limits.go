package models

import (
	"errors"
	"fmt"
	"unicode/utf8"
)

// ErrFieldTooLong reports a notification field longer than its column, which Postgres
// rejects (SQLSTATE 22001) on every attempt.
var ErrFieldTooLong = errors.New("notification field exceeds its column length")

// Column widths (in characters) of the notification fields callers set. They match the
// varchar sizes on Notification and BaseModel; TestNotificationFieldLimitsMatchColumns
// checks them against a migrated database.
const (
	maxIDLength         = 50
	maxProfileIDLength  = 250
	maxShortFieldLength = 50
	MaxNotificationType = 64
)

type fieldLimit struct {
	column string
	value  string
	max    int
}

func (model *Notification) fieldLimits() []fieldLimit {
	return []fieldLimit{
		{"id", model.ID, maxIDLength},
		{"parent_id", model.ParentID, maxShortFieldLength},
		{"transient_id", model.TransientID, maxShortFieldLength},
		{"template_id", model.TemplateID, maxShortFieldLength},
		{"language_id", model.LanguageID, maxShortFieldLength},
		{"route_id", model.RouteID, maxShortFieldLength},
		{"notification_type", model.NotificationType, MaxNotificationType},
		{"sender_profile_id", model.SenderProfileID, maxProfileIDLength},
		{"sender_profile_type", model.SenderProfileType, maxShortFieldLength},
		{"sender_contact_id", model.SenderContactID, maxShortFieldLength},
		{"recipient_profile_id", model.RecipientProfileID, maxShortFieldLength},
		{"recipient_profile_type", model.RecipientProfileType, maxShortFieldLength},
		{"recipient_contact_id", model.RecipientContactID, maxShortFieldLength},
	}
}

// ValidateFieldLengths reports, wrapping ErrFieldTooLong, the first caller-set field
// that does not fit its column. Such a notification can never be stored, so callers
// reject it up front instead of failing (and retrying) the insert.
func (model *Notification) ValidateFieldLengths() error {
	for _, f := range model.fieldLimits() {
		if n := utf8.RuneCountInString(f.value); n > f.max {
			return fmt.Errorf("%w: %s is %d characters, at most %d allowed", ErrFieldTooLong, f.column, n, f.max)
		}
	}
	return nil
}

// NotificationColumnLimits maps each caller-set notification column to the length
// ValidateFieldLengths allows it.
func NotificationColumnLimits() map[string]int {
	limits := map[string]int{}
	for _, f := range (&Notification{}).fieldLimits() {
		limits[f.column] = f.max
	}
	return limits
}
