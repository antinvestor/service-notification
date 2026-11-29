package models

import (
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"github.com/pitabwire/frame/v3/data"
	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
)

func TestNotificationStatusSupersedes(t *testing.T) {
	st := func(id string, state commonv1.STATE, status commonv1.STATUS) *NotificationStatus {
		s := &NotificationStatus{State: int32(state), Status: int32(status)}
		s.ID = id
		return s
	}
	initial := st("a", commonv1.STATE_CREATED, commonv1.STATUS_QUEUED)
	pending := st("b", commonv1.STATE_CHECKED, commonv1.STATUS_QUEUED)
	routed := st("c", commonv1.STATE_ACTIVE, commonv1.STATUS_QUEUED)
	inProcess := st("d", commonv1.STATE_ACTIVE, commonv1.STATUS_IN_PROCESS)
	success := st("e", commonv1.STATE_ACTIVE, commonv1.STATUS_SUCCESSFUL)
	failed := st("f", commonv1.STATE_INACTIVE, commonv1.STATUS_FAILED)

	tests := []struct {
		name    string
		next    *NotificationStatus
		current *NotificationStatus
		want    bool
	}{
		{name: "no current status", next: initial, current: nil, want: true},
		{name: "same status redelivered", next: routed, current: routed, want: true},
		{name: "release after pending", next: routed, current: pending, want: true},
		{name: "routing after initial", next: routed, current: initial, want: true},
		{name: "initial after routing", next: initial, current: routed, want: false},
		{name: "routing after in process", next: routed, current: inProcess, want: false},
		{name: "in process after success", next: inProcess, current: success, want: false},
		{name: "queued after failure", next: routed, current: failed, want: false},
		{name: "late failure after success", next: failed, current: success, want: false},
		{name: "success after failure", next: success, current: failed, want: true},
		{name: "failure the provider reports after the success", next: withProviderTime(failed, "2026-11-29T10:00:05Z"),
			current: withProviderTime(success, "2026-11-29T10:00:00Z"), want: true},
		{name: "failure the provider reports before the success", next: withProviderTime(failed, "2026-11-29T09:59:00Z"),
			current: withProviderTime(success, "2026-11-29T10:00:00Z"), want: false},
		{name: "failure with a provider time over a success without one", next: withProviderTime(failed, "2026-11-29T10:00:05Z"),
			current: success, want: false},
		{name: "repeated failure", next: st("g", commonv1.STATE_INACTIVE, commonv1.STATUS_FAILED), current: failed, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, tt.next.Supersedes(tt.current))
		})
	}
}

func withProviderTime(s *NotificationStatus, at string) *NotificationStatus {
	c := *s
	c.ID = s.ID + "-" + at
	c.Extra = data.JSONMap{StatusExtraProviderTime: at}
	return &c
}

func TestNewInitialStatus(t *testing.T) {
	out := &Notification{OutBound: true}
	out.ID = "n1"
	out.TenantID, out.PartitionID = "t", "p"
	st := NewInitialStatus(out)
	require.Equal(t, InitialStatusID("n1"), st.GetID())
	require.Equal(t, InitialStatusID("n1"), NewInitialStatus(out).GetID(), "deterministic across redeliveries")
	require.Equal(t, int32(commonv1.STATUS_QUEUED), st.Status)
	require.Equal(t, int32(commonv1.STATE_CREATED), st.State)
	require.Equal(t, "t", st.TenantID)
	require.Equal(t, "p", st.PartitionID)

	in := &Notification{}
	in.ID = "n2"
	require.Equal(t, int32(commonv1.STATUS_UNKNOWN), NewInitialStatus(in).Status)
	require.NotEqual(t, InitialStatusID("n1"), InitialStatusID("n2"))
}

// The initial status id is a valid xid (frame derives created_at from it), deterministic,
// distinct from the notification id, and carries the notification's time so it sorts with it.
func TestInitialStatusIDIsDeterministicXID(t *testing.T) {
	nid := xid.New().String()
	id := InitialStatusID(nid)
	require.Equal(t, id, InitialStatusID(nid))
	require.NotEqual(t, nid, id)

	parsed, err := xid.FromString(id)
	require.NoError(t, err)
	notification, err := xid.FromString(nid)
	require.NoError(t, err)
	require.Equal(t, notification.Time(), parsed.Time())

	_, err = xid.FromString(InitialStatusID("not-an-xid"))
	require.NoError(t, err, "a non-xid notification id still yields a valid xid")
}
