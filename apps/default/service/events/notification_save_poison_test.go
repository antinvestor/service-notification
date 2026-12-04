package events

import (
	"strings"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/queue"
	"github.com/stretchr/testify/require"
)

// Billing sends Type "billing_document" (16 characters). notification_type was
// varchar(10), so the insert failed with SQLSTATE 22001 on every delivery and the
// message was redelivered forever. It is now stored and routed like any other send.
func (s *SaveOrderingSuite) Test_SaveStoresBillingDocumentType() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, repos := s.createRepos(t, dep)

		n := released(outboundNotification(ctx))
		n.NotificationType = "billing_document"
		rec := &recordingEvents{}
		require.NoError(t, NewNotificationSave(ctx, rec, repos.notifications, repos.statuses).Execute(ctx, n))

		saved, err := repos.notifications.GetByID(ctx, n.GetID())
		require.NoError(t, err)
		require.Equal(t, "billing_document", saved.NotificationType)
		require.Len(t, rec.emitted[NotificationOutRouteEvent], 1, "routed like any other send")
	})
}

// A save that can never succeed fails permanently: the error wraps queue.ErrNotRetryable
// (so the message is acked, not redelivered), a failed status records it, and a
// redelivery records nothing more.
func (s *SaveOrderingSuite) Test_SaveFailsPermanentlyWhenUnstorable() {
	tests := []struct {
		name string
		// narrow, when set, shrinks notification_type as on databases from before the fix,
		// so the database (not validation) rejects the value.
		narrow bool
		typ    string
		cause  func(t *testing.T, err error)
	}{
		{
			name: "type longer than its column is rejected before the insert",
			typ:  strings.Repeat("t", models.MaxNotificationType+1),
			cause: func(t *testing.T, err error) {
				require.ErrorIs(t, err, models.ErrFieldTooLong)
			},
		},
		{
			name:   "value the database rejects (SQLSTATE 22001)",
			narrow: true,
			typ:    "billing_document",
			cause: func(t *testing.T, err error) {
				require.True(t, isPermanentDataError(err), "the database error is kept: %v", err)
			},
		},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
				ctx, repos := s.createRepos(t, dep)
				if tt.narrow {
					require.NoError(t, repos.owner.DB(ctx, false).
						Exec("ALTER TABLE notifications ALTER COLUMN notification_type TYPE varchar(10)").Error)
				}

				n := released(outboundNotification(ctx))
				n.NotificationType = tt.typ
				rec := &recordingEvents{}
				handler := NewNotificationSave(ctx, rec, repos.notifications, repos.statuses)

				err := handler.Execute(ctx, n)
				require.Error(t, err)
				require.ErrorIs(t, err, queue.ErrNotRetryable, "a permanent failure must not be redelivered")
				require.True(t, queue.IsTerminal(err))
				tt.cause(t, err)

				_, getErr := repos.notifications.GetByID(ctx, n.GetID())
				require.True(t, data.ErrorIsNoRows(getErr), "nothing half-stored: %v", getErr)
				require.Empty(t, rec.emitted[NotificationOutRouteEvent], "never routed")

				failed, err := repos.statuses.GetByID(ctx, models.FailedSaveStatusID(n.GetID()))
				require.NoError(t, err, "the failure is recorded")
				require.Equal(t, n.GetID(), failed.NotificationID)
				require.Equal(t, int32(commonv1.STATUS_FAILED), failed.Status)
				require.Equal(t, saveFailedStep, failed.Extra.GetString("step"))
				require.NotEmpty(t, failed.Extra.GetString("error"))

				// A redelivery (before the fix reached the broker) fails the same way and
				// records the failure once.
				err = handler.Execute(ctx, redeliveredNotification(n))
				require.ErrorIs(t, err, queue.ErrNotRetryable)
				statuses, err := repos.statuses.GetByNotificationID(ctx, n.GetID())
				require.NoError(t, err)
				failedCount := 0
				for _, st := range statuses {
					if st.Status == int32(commonv1.STATUS_FAILED) {
						failedCount++
					}
				}
				require.Equal(t, 1, failedCount, "the failure is recorded once")
			})
		})
	}
}
