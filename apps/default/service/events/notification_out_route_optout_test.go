package events

import (
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
)

// optOutCase describes one routing decision for a recipient that may have opted out.
type optOutCase struct {
	name string
	// recipient
	profileID string
	contactID string
	// sendType and routeWhatsApp force a channel (type, or the explicit WhatsApp route).
	sendType      string
	routeWhatsApp bool
	// optOuts are (contact, channel) pairs recorded before routing, optOutAge ago.
	optOuts   [][2]string
	optOutAge time.Duration
	// parent, when set, is an inbound message the notification replies to.
	parent *replyParent
	// exempt marks a send that ignores opt-outs (a sign-in code).
	exempt bool

	wantChannel string
	wantContact string
	wantOptOut  string // channel of a step=opt_out failure
}

type replyParent struct {
	sender  string
	channel string
	age     time.Duration
	out     bool
	// isStop makes the parent the message that recorded the opt-outs.
	isStop bool
	// foreignRoute: the message arrived on another partition's receive route.
	foreignRoute bool
	// answered: an earlier reply to the message exists (only one is let through).
	answered bool
}

func (s *NotificationOutRouteTestSuite) Test_OptOutRouting() {
	phone := func(id string) *profilev1.ContactObject {
		return &profilev1.ContactObject{Id: id, Type: profilev1.ContactType_MSISDN, Detail: "+254700000009", Verified: true}
	}
	mail := func(id string) *profilev1.ContactObject {
		return &profilev1.ContactObject{Id: id, Type: profilev1.ContactType_EMAIL, Detail: "x@example.com", Verified: true}
	}
	profiles := map[string]*profilev1.ProfileObject{}
	addProfile := func(id string, contacts ...*profilev1.ContactObject) string {
		profiles[id] = &profilev1.ProfileObject{Id: id, Contacts: contacts}
		return id
	}

	tests := []optOutCase{
		{name: "profile: whatsapp opted out falls back to sms",
			profileID: addProfile("p1", phone("c1")), optOuts: [][2]string{{"c1", "whatsapp"}},
			wantChannel: "sms", wantContact: "c1"},
		{name: "profile: no opt-out prefers whatsapp",
			profileID: addProfile("p2", phone("c2")), wantChannel: "whatsapp", wantContact: "c2"},
		{name: "profile: phone fully opted out uses email",
			profileID: addProfile("p3", phone("c3"), mail("c3m")), optOuts: [][2]string{{"c3", "whatsapp"}, {"c3", "sms"}},
			wantChannel: "email", wantContact: "c3m"},
		{name: "profile: every channel opted out fails",
			profileID: addProfile("p4", phone("c4")), optOuts: [][2]string{{"c4", "whatsapp"}, {"c4", "sms"}},
			wantOptOut: "whatsapp"},
		{name: "profile: forced whatsapp opted out fails without fallback",
			profileID: addProfile("p5", phone("c5")), sendType: "whatsapp", optOuts: [][2]string{{"c5", "whatsapp"}},
			wantOptOut: "whatsapp"},
		{name: "profile: a second phone is used when the first opted out",
			profileID: addProfile("p6", phone("c6a"), phone("c6b")), optOuts: [][2]string{{"c6a", "whatsapp"}, {"c6a", "sms"}},
			wantChannel: "whatsapp", wantContact: "c6b"},
		{name: "contact: whatsapp opted out falls back to sms",
			contactID: contactOf(addProfile("p7", phone("c7"))), optOuts: [][2]string{{"c7", "whatsapp"}},
			wantChannel: "sms", wantContact: "c7"},
		{name: "contact: forced whatsapp opted out fails",
			contactID: contactOf(addProfile("p8", phone("c8"))), sendType: "whatsapp", optOuts: [][2]string{{"c8", "whatsapp"}},
			wantOptOut: "whatsapp"},
		{name: "contact: explicit route opted out fails",
			contactID: contactOf(addProfile("p9", phone("c9"))), routeWhatsApp: true, optOuts: [][2]string{{"c9", "whatsapp"}},
			wantOptOut: "whatsapp"},
		{name: "contact: all channels opted out fails",
			contactID: contactOf(addProfile("p10", phone("c10"))), optOuts: [][2]string{{"c10", "whatsapp"}, {"c10", "sms"}},
			wantOptOut: "whatsapp"},
		{name: "contact: opt-out of another contact does not apply",
			contactID: contactOf(addProfile("p11", phone("c11"))), optOuts: [][2]string{{"c-other", "whatsapp"}},
			wantChannel: "whatsapp", wantContact: "c11"},
		{name: "reply: within 24h to the sender's own message is sent",
			contactID: contactOf(addProfile("p12", phone("c12"))), sendType: "whatsapp", optOuts: [][2]string{{"c12", "whatsapp"}},
			parent: &replyParent{sender: "c12", channel: "whatsapp", age: time.Hour, isStop: true}, wantChannel: "whatsapp", wantContact: "c12"},
		{name: "reply: older than 24h is refused",
			contactID: contactOf(addProfile("p13", phone("c13"))), sendType: "whatsapp", optOuts: [][2]string{{"c13", "whatsapp"}},
			parent: &replyParent{sender: "c13", channel: "whatsapp", age: 25 * time.Hour, isStop: true}, wantOptOut: "whatsapp"},
		{name: "reply: to another sender's message is refused",
			contactID: contactOf(addProfile("p14", phone("c14"))), sendType: "whatsapp", optOuts: [][2]string{{"c14", "whatsapp"}},
			parent: &replyParent{sender: "c-someone-else", channel: "whatsapp", age: time.Hour, isStop: true}, wantOptOut: "whatsapp"},
		{name: "reply: to an outbound message is refused",
			contactID: contactOf(addProfile("p15", phone("c15"))), sendType: "whatsapp", optOuts: [][2]string{{"c15", "whatsapp"}},
			parent: &replyParent{sender: "c15", channel: "whatsapp", age: time.Hour, out: true, isStop: true}, wantOptOut: "whatsapp"},
		{name: "reply: exemption covers only the inbound channel",
			contactID: contactOf(addProfile("p16", phone("c16"))), sendType: "sms", optOuts: [][2]string{{"c16", "whatsapp"}, {"c16", "sms"}},
			parent: &replyParent{sender: "c16", channel: "whatsapp", age: time.Hour, isStop: true}, wantOptOut: "sms"},
		{name: "reply: profile-addressed reply reaches the sender's contact",
			profileID: addProfile("p17", phone("c17")), optOuts: [][2]string{{"c17", "whatsapp"}, {"c17", "sms"}},
			parent: &replyParent{sender: "c17", channel: "whatsapp", age: time.Minute, isStop: true}, wantChannel: "whatsapp", wantContact: "c17"},
		{name: "reply: to a message the contact sent after the STOP is sent",
			contactID: contactOf(addProfile("p20", phone("c20"))), sendType: "whatsapp", optOuts: [][2]string{{"c20", "whatsapp"}},
			optOutAge: time.Hour, parent: &replyParent{sender: "c20", channel: "whatsapp", age: 10 * time.Minute},
			wantChannel: "whatsapp", wantContact: "c20"},
		{name: "reply: to a message sent before the STOP is refused",
			contactID: contactOf(addProfile("p21", phone("c21"))), sendType: "whatsapp", optOuts: [][2]string{{"c21", "whatsapp"}},
			optOutAge: time.Hour, parent: &replyParent{sender: "c21", channel: "whatsapp", age: 2 * time.Hour},
			wantOptOut: "whatsapp"},
		{name: "reply: from a partition that does not own the inbound route is refused",
			contactID: contactOf(addProfile("p22", phone("c22"))), sendType: "whatsapp", optOuts: [][2]string{{"c22", "whatsapp"}},
			parent: &replyParent{sender: "c22", channel: "whatsapp", age: time.Minute, isStop: true, foreignRoute: true}, wantOptOut: "whatsapp"},
		{name: "reply: only one reply per message is let through",
			contactID: contactOf(addProfile("p23", phone("c23"))), sendType: "whatsapp", optOuts: [][2]string{{"c23", "whatsapp"}},
			parent: &replyParent{sender: "c23", channel: "whatsapp", age: time.Minute, isStop: true, answered: true}, wantOptOut: "whatsapp"},
		{name: "sign-in code reaches an opted-out contact on whatsapp",
			contactID: contactOf(addProfile("p24", phone("c24"))), sendType: "whatsapp", optOuts: [][2]string{{"c24", "whatsapp"}, {"c24", "sms"}},
			exempt: true, wantChannel: "whatsapp", wantContact: "c24"},
		{name: "sign-in code reaches a fully opted-out profile",
			profileID: addProfile("p25", phone("c25")), optOuts: [][2]string{{"c25", "whatsapp"}, {"c25", "sms"}},
			exempt: true, wantChannel: "whatsapp", wantContact: "c25"},
		{name: "profile with explicit route: opted-out contact is not used",
			profileID: addProfile("p18", phone("c18")), routeWhatsApp: true, optOuts: [][2]string{{"c18", "whatsapp"}},
			wantOptOut: "whatsapp"},
		{name: "profile with explicit route: pins a contact that did not opt out",
			profileID: addProfile("p19", phone("c19a"), phone("c19b")), routeWhatsApp: true, optOuts: [][2]string{{"c19a", "whatsapp"}},
			wantChannel: "whatsapp", wantContact: "c19b"},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, notificationRepo, routeRepo, optOutRepo := s.createReposWithOptOuts(t, dep)

		waRoute := &models.Route{Name: "wa", Mode: models.RouteModeTransmit, RouteType: models.RouteTypeWhatsAppForm, Uri: "mem://wa"}
		waRoute.GenID(ctx)
		waRoute.TenantID, waRoute.PartitionID = seededTenantID, seededPartitionID
		require.NoError(t, routeRepo.Create(ctx, waRoute))
		// Receive routes the replied-to messages arrive on: the partition's own and
		// another partition's.
		rxRoute := &models.Route{Name: "wa rx", Mode: models.RouteModeReceive, RouteType: models.RouteTypeWhatsAppForm, Uri: "mem://wa-rx"}
		rxRoute.GenID(ctx)
		rxRoute.TenantID, rxRoute.PartitionID = seededTenantID, seededPartitionID
		require.NoError(t, routeRepo.Create(ctx, rxRoute))
		foreignRx := &models.Route{Name: "wa rx other", Mode: models.RouteModeReceive, RouteType: models.RouteTypeWhatsAppForm, Uri: "mem://wa-rx-2"}
		foreignRx.GenID(ctx)
		foreignRx.TenantID, foreignRx.PartitionID = "other-tenant", "other-partition"
		require.NoError(t, routeRepo.Create(repository.SystemScope(ctx, "test"), foreignRx))
		wantRoute := map[string]string{"whatsapp": waRoute.GetID(), "sms": seededSMSRouteID, "email": seededMailRouteID}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				n := &models.Notification{RecipientProfileID: tt.profileID, RecipientContactID: tt.contactID,
					NotificationType: tt.sendType, OutBound: true, OptOutExempt: tt.exempt}
				if tt.routeWhatsApp {
					n.RouteID = waRoute.GetID()
				}
				if tt.parent != nil {
					parent := &models.Notification{SenderContactID: tt.parent.sender, NotificationType: tt.parent.channel,
						OutBound: tt.parent.out, Message: "hi"}
					// Created at id time: an xid from the past backdates the message.
					parent.ID = xid.NewWithTime(time.Now().Add(-tt.parent.age)).String()
					parent.TenantID, parent.PartitionID = "integration-tenant", "integration-partition"
					parent.RouteID = rxRoute.GetID()
					if tt.parent.foreignRoute {
						parent.RouteID = foreignRx.GetID()
					}
					require.NoError(t, notificationRepo.Create(ctx, parent))
					n.ParentID = parent.GetID()
					if tt.parent.answered {
						earlier := &models.Notification{ParentID: parent.GetID(), OutBound: true, NotificationType: "whatsapp",
							RecipientContactID: tt.contactID, Message: "first reply"}
						// The lowest id: an xid from before the reply.
						earlier.ID = xid.NewWithTime(time.Now().Add(-time.Second)).String()
						earlier.TenantID, earlier.PartitionID = seededTenantID, seededPartitionID
						require.NoError(t, notificationRepo.Create(ctx, earlier))
					}
				}
				for _, o := range tt.optOuts {
					record := &models.ContactOptOut{ContactID: o[0], Channel: o[1], Keyword: "STOP", NotificationID: "inbound-x"}
					if tt.parent != nil && tt.parent.isStop {
						record.NotificationID = n.ParentID
					}
					record.ID = xid.NewWithTime(time.Now().Add(-tt.optOutAge)).String()
					require.NoError(t, optOutRepo.Create(ctx, record))
				}
				n.GenID(ctx)
				n.TenantID, n.PartitionID = seededTenantID, seededPartitionID
				require.NoError(t, notificationRepo.Create(ctx, n))

				rec := &recordingEvents{}
				handler := NewNotificationOutRoute(ctx, rec, &profilesByID{profiles: profiles}, notificationRepo, routeRepo, optOutRepo)
				id := n.GetID()
				require.NoError(t, handler.Execute(ctx, &id))

				statuses := rec.statuses()
				require.Len(t, statuses, 1)
				saved, err := notificationRepo.GetByID(ctx, id)
				require.NoError(t, err)

				if tt.wantOptOut != "" {
					require.Equal(t, int32(commonv1.STATUS_FAILED), statuses[0].Status)
					require.Equal(t, StepOptOut, statuses[0].Extra["step"])
					require.Equal(t, tt.wantOptOut, statuses[0].Extra["channel"])
					require.Empty(t, rec.emitted[NotificationOutQueueEvent], "an opted-out send is not delivered")
					require.Empty(t, statuses[0].Extra[models.StatusExtraFallbackChannel], "no fallback after an opt-out")
					return
				}
				require.Equal(t, int32(commonv1.STATUS_QUEUED), statuses[0].Status, "status extra: %v", statuses[0].Extra)
				require.Equal(t, tt.wantChannel, saved.NotificationType)
				require.Equal(t, wantRoute[tt.wantChannel], saved.RouteID)
				require.Equal(t, tt.wantContact, saved.RecipientContactID)
				require.Len(t, rec.emitted[NotificationOutQueueEvent], 1)
			})
		}

		t.Run("opt-in restores the channel", func(t *testing.T) {
			require.NoError(t, optOutRepo.OptIn(ctx, "c1", "whatsapp"))
			got, err := optOutRepo.OptedOut(ctx, "c1")
			require.NoError(t, err)
			require.False(t, got.Has("c1", "whatsapp"))
			// Opting out again after an opt-in works (the key is free again).
			require.NoError(t, optOutRepo.OptOut(ctx, "c1", "whatsapp", "STOP", "inbound-y"))
			require.NoError(t, optOutRepo.OptOut(ctx, "c1", "whatsapp", "STOP", "inbound-y"), "idempotent")
			got, err = optOutRepo.OptedOut(ctx, "c1")
			require.NoError(t, err)
			require.True(t, got.Has("c1", "whatsapp"))
		})
	})
}

// contactOf returns the first contact id of the profile just added (fixtures above).
func contactOf(profileID string) string {
	return map[string]string{
		"p7": "c7", "p8": "c8", "p9": "c9", "p10": "c10", "p11": "c11", "p12": "c12",
		"p13": "c13", "p14": "c14", "p15": "c15", "p16": "c16", "p20": "c20", "p21": "c21",
		"p22": "c22", "p23": "c23", "p24": "c24",
	}[profileID]
}

// A contact not linked to any profile: profile answers GetByContact with a synthetic
// profile without an id holding just the contact. It routes like any contact.
func (s *NotificationOutRouteTestSuite) Test_UnlinkedContactRoutes() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, notificationRepo, routeRepo, optOutRepo := s.createReposWithOptOuts(t, dep)
		profiles := &profilesByID{byContact: map[string]*profilev1.ProfileObject{
			"c-unlinked": {Type: profilev1.ProfileType_PERSON, Contacts: []*profilev1.ContactObject{
				{Id: "c-unlinked", Type: profilev1.ContactType_MSISDN, Detail: "+254700000100"}}},
		}}

		n := &models.Notification{RecipientContactID: "c-unlinked", OutBound: true, Message: "hello"}
		n.GenID(ctx)
		n.TenantID, n.PartitionID = seededTenantID, seededPartitionID
		require.NoError(t, notificationRepo.Create(ctx, n))

		rec := &recordingEvents{}
		id := n.GetID()
		require.NoError(t, NewNotificationOutRoute(ctx, rec, profiles, notificationRepo, routeRepo, optOutRepo).Execute(ctx, &id))

		statuses := rec.statuses()
		require.Len(t, statuses, 1)
		require.Equal(t, int32(commonv1.STATUS_QUEUED), statuses[0].Status, "extra: %v", statuses[0].Extra)
		saved, err := notificationRepo.GetByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, seededSMSRouteID, saved.RouteID, "the seeded partition has no whatsapp route")
		require.Equal(t, "c-unlinked", saved.RecipientContactID)
		require.Empty(t, saved.RecipientProfileID)
		require.Len(t, rec.emitted[NotificationOutQueueEvent], 1)
	})
}

// Sign-in codes from any partition go out on the platform partition's send route (the
// platform's own WhatsApp number); everything else uses the partition's routes, and a
// code falls back to them when the platform has no route for the channel.
func (s *NotificationOutRouteTestSuite) Test_SignInCodesUsePlatformRoute() {
	phone := func(id string) *profilev1.ContactObject {
		return &profilev1.ContactObject{Id: id, Type: profilev1.ContactType_MSISDN, Detail: "+254700000009", Verified: true}
	}
	profiles := map[string]*profilev1.ProfileObject{
		"pp1": {Id: "pp1", Contacts: []*profilev1.ContactObject{phone("cp1")}},
		"pp2": {Id: "pp2", Contacts: []*profilev1.ContactObject{
			{Id: "cm2", Type: profilev1.ContactType_EMAIL, Detail: "x@example.com", Verified: true}}},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, notificationRepo, routeRepo, optOutRepo := s.createReposWithOptOuts(t, dep)
		system := repository.SystemScope(ctx, "test")

		own := &models.Route{Name: "wa cv", Mode: models.RouteModeTransmit, RouteType: models.RouteTypeWhatsAppForm, Uri: "mem://wa-cv"}
		own.GenID(ctx)
		own.TenantID, own.PartitionID = seededTenantID, seededPartitionID
		require.NoError(t, routeRepo.Create(ctx, own))
		platform := &models.Route{Name: "wa platform", Mode: models.RouteModeTransmit, RouteType: models.RouteTypeWhatsAppForm, Uri: "mem://wa-platform"}
		platform.GenID(ctx)
		platform.TenantID, platform.PartitionID = "platform-tenant", "platform-partition"
		require.NoError(t, routeRepo.Create(system, platform))

		platformMail := &models.Route{Name: "mail platform", Mode: models.RouteModeTransmit, RouteType: models.RouteTypeEmailForm, Uri: "mem://mail-platform"}
		platformMail.GenID(ctx)
		platformMail.TenantID, platformMail.PartitionID = "platform-tenant", "platform-partition"
		require.NoError(t, routeRepo.Create(system, platformMail))

		routeTo := func(t *testing.T, contact, priorityPartition string, exempt bool) *models.Notification {
			n := &models.Notification{RecipientContactID: contact, OutBound: true, OptOutExempt: exempt}
			n.GenID(ctx)
			n.TenantID, n.PartitionID = seededTenantID, seededPartitionID
			require.NoError(t, notificationRepo.Create(ctx, n))
			handler := NewNotificationOutRoute(ctx, &recordingEvents{}, &profilesByID{profiles: profiles}, notificationRepo, routeRepo, optOutRepo).
				WithPriorityRoutePartition(priorityPartition)
			id := n.GetID()
			require.NoError(t, handler.Execute(ctx, &id))
			saved, err := notificationRepo.GetByID(ctx, id)
			require.NoError(t, err)
			return saved
		}
		route := func(t *testing.T, priorityPartition string, exempt bool) *models.Notification {
			return routeTo(t, "cp1", priorityPartition, exempt)
		}

		require.Equal(t, platform.GetID(), route(t, "platform-partition", true).RouteID, "a sign-in code uses the platform number")
		require.Equal(t, own.GetID(), route(t, "platform-partition", false).RouteID, "other messages use the partition's number")
		require.Equal(t, own.GetID(), route(t, "", true).RouteID, "without a platform partition, the partition's number")
		require.Equal(t, own.GetID(), route(t, "empty-partition", true).RouteID, "no platform route for the channel: the partition's")
		require.Equal(t, seededMailRouteID, routeTo(t, "cm2", "platform-partition", true).RouteID,
			"an email code keeps its partition's sender: only WhatsApp codes use the platform number")
	})
}

// A notification naming its route may only name a route of its own partition, or, for a
// sign-in code, the platform's route: the integration sends with the credentials of the
// partition owning the route. Any other route is refused and the notification fails.
func (s *NotificationOutRouteTestSuite) Test_ExplicitRouteMustBeOwnPartitions() {
	profiles := map[string]*profilev1.ProfileObject{"pp1": {Id: "pp1", Contacts: []*profilev1.ContactObject{
		{Id: "cp1", Type: profilev1.ContactType_MSISDN, Detail: "+254700000009", Verified: true}}}}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		ctx, notificationRepo, routeRepo, optOutRepo := s.createReposWithOptOuts(t, dep)
		system := repository.SystemScope(ctx, "test")
		addRoute := func(tenantID, partitionID, routeType string) *models.Route {
			r := &models.Route{Name: "tx", Mode: models.RouteModeTransmit, RouteType: routeType, Uri: "mem://tx-" + util.IDString()}
			r.GenID(ctx)
			r.TenantID, r.PartitionID = tenantID, partitionID
			require.NoError(t, routeRepo.Create(system, r))
			return r
		}
		own := addRoute(seededTenantID, seededPartitionID, models.RouteTypeWhatsAppForm)
		platform := addRoute("platform-tenant", "platform-partition", models.RouteTypeWhatsAppForm)
		platformSMS := addRoute("platform-tenant", "platform-partition", models.RouteTypeSMSForm)
		other := addRoute("other-tenant", "other-partition", models.RouteTypeWhatsAppForm)
		sameTenant := addRoute(seededTenantID, "other-partition", models.RouteTypeWhatsAppForm)

		tests := []struct {
			name    string
			route   *models.Route
			exempt  bool
			allowed bool
		}{
			{name: "the partition's own route", route: own, allowed: true},
			{name: "another tenant's route", route: other},
			{name: "another partition of the same tenant", route: sameTenant},
			{name: "the platform's route for an ordinary message", route: platform},
			{name: "the platform's route for a sign-in code", route: platform, exempt: true, allowed: true},
			{name: "the platform's route of another channel for a sign-in code", route: platformSMS, exempt: true},
			{name: "another tenant's route for a sign-in code", route: other, exempt: true},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				n := &models.Notification{RecipientContactID: "cp1", OutBound: true, OptOutExempt: tt.exempt, RouteID: tt.route.GetID()}
				n.GenID(ctx)
				n.TenantID, n.PartitionID = seededTenantID, seededPartitionID
				require.NoError(t, notificationRepo.Create(ctx, n))
				rec := &recordingEvents{}
				handler := NewNotificationOutRoute(ctx, rec, &profilesByID{profiles: profiles}, notificationRepo, routeRepo, optOutRepo).
					WithPriorityRoutePartition("platform-partition")
				id := n.GetID()
				require.NoError(t, handler.Execute(ctx, &id), "a refused route is not redelivered")

				statuses := rec.statuses()
				require.Len(t, statuses, 1)
				saved, err := notificationRepo.GetByID(ctx, id)
				require.NoError(t, err)
				if tt.allowed {
					require.Equal(t, int32(commonv1.STATUS_QUEUED), statuses[0].Status, "extra: %v", statuses[0].Extra)
					require.NotNil(t, saved.RoutedAt)
					require.Len(t, rec.emitted[NotificationOutQueueEvent], 1)
					return
				}
				require.Equal(t, int32(commonv1.STATUS_FAILED), statuses[0].Status)
				require.Contains(t, statuses[0].Extra["error"], ErrRouteNotAllowed.Error())
				require.Nil(t, saved.RoutedAt, "a refused notification is never handed to delivery")
				require.Empty(t, rec.emitted[NotificationOutQueueEvent])
			})
		}
	})
}
