package events

import (
	"context"
	"sync"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	aconfig "github.com/antinvestor/service-notification/apps/default/config"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	internaltests "github.com/antinvestor/service-notification/pkg/tests"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// Seeded by migrations/0001/20191224_initialization.sql: partition with an sms and an email route.
const (
	seededPartitionID = "c2f4j7au6s7f91uqnokg"
	seededTenantID    = "c2f4j7au6s7f91uqnojg"
	seededSMSRouteID  = "9bsv0s23l8og00vgjq7g"
	seededMailRouteID = "9bsv0s23l8og00vgjq1g"
)

// recordingEvents captures emitted events instead of dispatching them.
type recordingEvents struct {
	events.Manager
	mu      sync.Mutex
	emitted map[string][]any
}

func (r *recordingEvents) Emit(_ context.Context, name string, payload any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.emitted == nil {
		r.emitted = map[string][]any{}
	}
	r.emitted[name] = append(r.emitted[name], payload)
	return nil
}

func (r *recordingEvents) statuses() []*models.NotificationStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*models.NotificationStatus
	for _, p := range r.emitted[NotificationStatusSaveEvent] {
		out = append(out, p.(*models.NotificationStatus))
	}
	return out
}

// profilesByID serves GetById from a fixed map, and GetByContact from the profile
// holding the contact; byContact overrides it (e.g. an unlinked contact's synthetic
// profile without an id).
type profilesByID struct {
	profilev1connect.ProfileServiceClient
	profiles  map[string]*profilev1.ProfileObject
	byContact map[string]*profilev1.ProfileObject
	// errByID fails GetById for an id with the given error.
	errByID map[string]error
}

func (p *profilesByID) GetByContact(_ context.Context, req *profilev1.GetByContactRequest) (*profilev1.GetByContactResponse, error) {
	if obj, ok := p.byContact[req.GetContact()]; ok {
		return &profilev1.GetByContactResponse{Data: obj}, nil
	}
	for _, obj := range p.profiles {
		for _, c := range obj.GetContacts() {
			if c.GetId() == req.GetContact() {
				return &profilev1.GetByContactResponse{Data: obj}, nil
			}
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, "contact not found")
}

func (p *profilesByID) GetById(_ context.Context, req *profilev1.GetByIdRequest) (*profilev1.GetByIdResponse, error) {
	if err, ok := p.errByID[req.GetId()]; ok {
		return nil, err
	}
	obj, ok := p.profiles[req.GetId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "profile not found")
	}
	return &profilev1.GetByIdResponse{Data: obj}, nil
}

type NotificationOutRouteTestSuite struct {
	internaltests.BaseTestSuite
}

func TestNotificationOutRouteSuite(t *testing.T) {
	suite.Run(t, new(NotificationOutRouteTestSuite))
}

func (s *NotificationOutRouteTestSuite) createReposWithOptOuts(t *testing.T, depOpts *definition.DependencyOption) (
	context.Context, repository.NotificationRepository, repository.RouteRepository, repository.OptOutRepository) {
	ctx := t.Context()
	cfg, err := config.FromEnv[aconfig.NotificationConfig]()
	require.NoError(t, err)
	cfg.DatabaseMigrate = true
	cfg.RunServiceSecurely = false
	cfg.ServerPort = ""

	res := depOpts.ByIsDatabase(ctx)
	testDS, cleanup, err := res.GetRandomisedDS(ctx, depOpts.Prefix())
	require.NoError(t, err)
	t.Cleanup(func() { cleanup(ctx) })

	cfg.DatabasePrimaryURL = []string{testDS.String()}
	cfg.DatabaseReplicaURL = []string{testDS.String()}

	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithConfig(&cfg), frame.WithDatastore(), frametests.WithNoopDriver())
	t.Cleanup(func() { internaltests.StopWhenIdle(svc) })
	svc.Init(ctx)
	dbPool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)

	require.NoError(t, repository.Migrate(ctx, svc.DatastoreManager(), "../../migrations/0001"))
	require.NoError(t, svc.Run(ctx, ""))

	return ctx, repository.NewNotificationRepository(ctx, dbPool, svc.WorkManager()),
		repository.NewRouteRepository(ctx, dbPool, svc.WorkManager()),
		repository.NewOptOutRepository(ctx, dbPool, svc.WorkManager())
}

func (s *NotificationOutRouteTestSuite) Test_ProfileOnlyRecipientRoutesByProfileContact() {
	profiles := map[string]*profilev1.ProfileObject{
		"p-phone": {Id: "p-phone", Contacts: []*profilev1.ContactObject{
			{Id: "c-mail-unverified", Type: profilev1.ContactType_EMAIL, Detail: "a@example.com"},
			{Id: "c-phone", Type: profilev1.ContactType_MSISDN, Detail: "+254700000001", Verified: true},
		}},
		"p-mail": {Id: "p-mail", Contacts: []*profilev1.ContactObject{
			{Id: "c-phone-optout", Type: profilev1.ContactType_MSISDN, Detail: "+254700000002", Verified: true,
				CommunicationLevel: profilev1.CommunicationLevel_NO_CONTACT},
			{Id: "c-mail", Type: profilev1.ContactType_EMAIL, Detail: "b@example.com", Verified: true},
		}},
		"p-none": {Id: "p-none"},
	}

	tests := []struct {
		name        string
		profileID   string
		wantRoute   string
		wantContact string
		wantChannel string
		wantStep    string
		wantFailed  bool
	}{
		{name: "verified phone routes by sms", profileID: "p-phone",
			wantRoute: seededSMSRouteID, wantContact: "c-phone", wantChannel: models.RouteTypeSMSForm, wantStep: "routed_for_queue"},
		{name: "opted-out phone is skipped for verified email", profileID: "p-mail",
			wantRoute: seededMailRouteID, wantContact: "c-mail", wantChannel: models.RouteTypeEmailForm, wantStep: "routed_for_queue"},
		{name: "profile without contacts fails with clear status", profileID: "p-none",
			wantFailed: true, wantStep: "resolve_recipient_contact"},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, notificationRepo, routeRepo, optOutRepo := s.createReposWithOptOuts(t, dep)

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				n := &models.Notification{RecipientProfileID: tt.profileID, OutBound: true}
				n.GenID(ctx)
				n.TenantID = seededTenantID
				n.PartitionID = seededPartitionID
				require.NoError(t, notificationRepo.Create(ctx, n))

				rec := &recordingEvents{}
				handler := NewNotificationOutRoute(ctx, rec, &profilesByID{profiles: profiles}, notificationRepo, routeRepo, optOutRepo)
				id := n.GetID()
				require.NoError(t, handler.Execute(ctx, &id))

				statuses := rec.statuses()
				require.Len(t, statuses, 1)
				require.Equal(t, tt.wantStep, statuses[0].Extra["step"])

				saved, err := notificationRepo.GetByID(ctx, id)
				require.NoError(t, err)

				if tt.wantFailed {
					require.Equal(t, int32(commonv1.STATUS_FAILED), statuses[0].Status)
					require.Equal(t, "recipient profile has no reachable contact", statuses[0].Extra["error"])
					require.Empty(t, saved.RouteID)
					require.Empty(t, rec.emitted[NotificationOutQueueEvent])
					return
				}

				require.Equal(t, int32(commonv1.STATUS_QUEUED), statuses[0].Status)
				require.Equal(t, tt.wantRoute, saved.RouteID)
				require.Equal(t, tt.wantContact, saved.RecipientContactID)
				require.Equal(t, tt.wantChannel, saved.NotificationType)
				require.Len(t, rec.emitted[NotificationOutQueueEvent], 1)
			})
		}
	})
}

// A recipient addressed by a profile id that names no profile and a contact id (a payer
// whose profile does not exist, e.g. a contact created by an integration) is routed by
// the contact; without a contact it fails as before.
func (s *NotificationOutRouteTestSuite) Test_UnknownProfileFallsBackToContact() {
	profiles := map[string]*profilev1.ProfileObject{
		"p-real": {Id: "p-real", Contacts: []*profilev1.ContactObject{
			{Id: "c-real-mail", Type: profilev1.ContactType_EMAIL, Detail: "r@example.com", Verified: true},
		}},
	}
	byContact := map[string]*profilev1.ProfileObject{
		// An unlinked contact comes back as a synthetic profile without an id.
		"c-payer-phone": {Contacts: []*profilev1.ContactObject{
			{Id: "c-payer-phone", Type: profilev1.ContactType_MSISDN, Detail: "+254700000009", Verified: true},
		}},
	}

	tests := []struct {
		name        string
		profileID   string
		contactID   string
		wantStep    string
		wantError   string
		wantRoute   string
		wantChannel string
		wantRetry   bool
	}{
		{name: "unknown profile, unlinked contact: routed by the contact",
			profileID: "zz-synthetic-payer", contactID: "c-payer-phone",
			wantStep: "routed_for_queue", wantRoute: seededSMSRouteID, wantChannel: models.RouteTypeSMSForm},
		{name: "unknown profile, no contact: fails at the profile lookup",
			profileID: "zz-synthetic-payer",
			wantStep:  "lookup_profile_by_id", wantError: "profile not found"},
		{name: "unknown profile, unknown contact: fails at the contact lookup",
			profileID: "zz-synthetic-payer", contactID: "c-missing",
			wantStep: "lookup_profile_by_contact", wantError: "profile not found for contact"},
		{name: "profile service unavailable with a contact id: retried, not rerouted",
			profileID: "p-flaky", contactID: "c-payer-phone", wantRetry: true},
		{name: "real profile with a contact id still uses the profile",
			profileID: "p-real", contactID: "c-real-mail",
			wantStep: "routed_for_queue", wantRoute: seededMailRouteID, wantChannel: models.RouteTypeEmailForm},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, notificationRepo, routeRepo, optOutRepo := s.createReposWithOptOuts(t, dep)

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				n := &models.Notification{RecipientProfileID: tt.profileID, RecipientContactID: tt.contactID, OutBound: true}
				n.GenID(ctx)
				n.TenantID = seededTenantID
				n.PartitionID = seededPartitionID
				require.NoError(t, notificationRepo.Create(ctx, n))

				rec := &recordingEvents{}
				handler := NewNotificationOutRoute(ctx, rec,
					&profilesByID{profiles: profiles, byContact: byContact, errByID: map[string]error{
						"p-flaky": connect.NewError(connect.CodeUnavailable, "profile service down"),
					}}, notificationRepo, routeRepo, optOutRepo)
				id := n.GetID()
				if tt.wantRetry {
					require.Error(t, handler.Execute(ctx, &id), "a transient profile error is returned for redelivery")
					require.Empty(t, rec.statuses(), "no status: the step is retried")
					require.Empty(t, rec.emitted[NotificationOutQueueEvent])
					saved, err := notificationRepo.GetByID(ctx, id)
					require.NoError(t, err)
					require.Empty(t, saved.RouteID)
					return
				}
				require.NoError(t, handler.Execute(ctx, &id))

				statuses := rec.statuses()
				require.Len(t, statuses, 1)
				require.Equal(t, tt.wantStep, statuses[0].Extra["step"])

				saved, err := notificationRepo.GetByID(ctx, id)
				require.NoError(t, err)
				if tt.wantError != "" {
					require.Equal(t, int32(commonv1.STATUS_FAILED), statuses[0].Status)
					require.Equal(t, tt.wantError, statuses[0].Extra["error"])
					require.Empty(t, saved.RouteID)
					require.Empty(t, rec.emitted[NotificationOutQueueEvent])
					return
				}
				require.Equal(t, int32(commonv1.STATUS_QUEUED), statuses[0].Status)
				require.Equal(t, tt.wantRoute, saved.RouteID)
				require.Equal(t, tt.contactID, saved.RecipientContactID)
				require.Equal(t, tt.profileID, saved.RecipientProfileID, "the addressed profile id is kept as sent")
				require.Equal(t, tt.wantChannel, saved.NotificationType)
				require.Len(t, rec.emitted[NotificationOutQueueEvent], 1)
			})
		}
	})
}
