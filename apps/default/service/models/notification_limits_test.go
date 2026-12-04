package models

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNotificationValidateFieldLengths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		n       Notification
		wantErr string
	}{
		{name: "empty", n: Notification{}},
		{name: "billing document type", n: Notification{NotificationType: "billing_document"}},
		{name: "type at width", n: Notification{NotificationType: strings.Repeat("t", MaxNotificationType)}},
		{name: "type over width", n: Notification{NotificationType: strings.Repeat("t", MaxNotificationType+1)},
			wantErr: "notification_type is 65 characters, at most 64 allowed"},
		{name: "width counts characters, not bytes", n: Notification{NotificationType: strings.Repeat("é", MaxNotificationType)}},
		{name: "sender profile id is wider", n: Notification{SenderProfileID: strings.Repeat("p", 250)}},
		{name: "recipient contact over width", n: Notification{RecipientContactID: strings.Repeat("c", 51)},
			wantErr: "recipient_contact_id"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.n.ValidateFieldLengths()
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, ErrFieldTooLong)
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}
