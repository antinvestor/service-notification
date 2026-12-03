package business_test

import (
	"context"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/tests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/types/known/structpb"
)

type OptOutTestSuite struct {
	tests.BaseTestSuite
}

func TestOptOutSuite(t *testing.T) {
	suite.Run(t, new(OptOutTestSuite))
}

// QueueIn records an opt-out (or removes it) only for an inbound WhatsApp or SMS message
// from a known contact whose whole text is a keyword; the message is still stored.
func (s *OptOutTestSuite) TestQueueInRecordsKeywords() {
	tests := []struct {
		name        string
		channel     string
		contact     bool
		text        string
		messageType string
		startOptOut bool
		// caller is "provider" (default: the WhatsApp integration's service account)
		// or "tenant" (a user or service that may only send).
		caller string
		// route is the route the message names: "rx" (default, the channel's live
		// receive route), "tx", "other-channel", "deleted" or "none".
		route      string
		wantOptOut bool
		wantMarker string
	}{
		{name: "whatsapp STOP opts out", channel: "whatsapp", contact: true, text: "STOP", wantOptOut: true, wantMarker: "opt_out"},
		{name: "sms swahili ACHA opts out", channel: "sms", contact: true, text: "acha.", wantOptOut: true, wantMarker: "opt_out"},
		{name: "repeat STOP stays opted out", channel: "whatsapp", contact: true, text: "Stop", startOptOut: true, wantOptOut: true, wantMarker: "opt_out"},
		{name: "START opts back in", channel: "whatsapp", contact: true, text: "start", startOptOut: true, wantMarker: "opt_in"},
		{name: "REJEA opts back in", channel: "sms", contact: true, text: "Rejea!", startOptOut: true, wantMarker: "opt_in"},
		{name: "a sentence with stop is a message", channel: "whatsapp", contact: true, text: "please stop the job post"},
		{name: "cancel is a message", channel: "whatsapp", contact: true, text: "cancel"},
		{name: "email is not a keyword channel", channel: "email", contact: true, text: "STOP"},
		{name: "no sender contact cannot opt out", channel: "whatsapp", text: "STOP"},
		{name: "typed whatsapp text opts out", channel: "whatsapp", contact: true, text: "STOP", messageType: "text", wantOptOut: true, wantMarker: "opt_out"},
		{name: "a button reply titled Stop is a menu choice", channel: "whatsapp", contact: true, text: "Stop", messageType: "interactive"},
		{name: "a captioned image is not a keyword", channel: "whatsapp", contact: true, text: "STOP", messageType: "image"},
		{name: "a tenant caller cannot opt a contact out", channel: "whatsapp", contact: true, text: "STOP", caller: "tenant"},
		{name: "a tenant caller cannot opt a contact back in", channel: "whatsapp", contact: true, text: "START", startOptOut: true,
			caller: "tenant", wantOptOut: true},
		{name: "no route: not applied", channel: "whatsapp", contact: true, text: "STOP", route: "none"},
		{name: "a send route is not a receive route", channel: "whatsapp", contact: true, text: "STOP", route: "tx"},
		{name: "a receive route of another channel", channel: "sms", contact: true, text: "STOP", route: "other-channel"},
		{name: "a deleted receive route", channel: "whatsapp", contact: true, text: "STOP", route: "deleted"},
	}

	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, resources := s.CreateService(t, dep)
		provider := providerContext(ctx)
		routes := map[string]string{}
		addRoute := func(key, mode, channel string, deleted bool) {
			r := &models.Route{Name: key, Mode: mode, RouteType: channel, Uri: "mem://" + key}
			r.GenID(provider)
			r.TenantID, r.PartitionID = providerTenant, providerPartition
			require.NoError(t, resources.RouteRepo.Create(provider, r))
			if deleted {
				require.NoError(t, resources.RouteRepo.Delete(provider, r.GetID()))
			}
			routes[key] = r.GetID()
		}
		addRoute("rx-whatsapp", models.RouteModeReceive, "whatsapp", false)
		addRoute("rx-sms", models.RouteModeTransceive, "sms", false)
		addRoute("rx-email", models.RouteModeReceive, "email", false)
		addRoute("tx-whatsapp", models.RouteModeTransmit, "whatsapp", false)
		addRoute("deleted-whatsapp", models.RouteModeReceive, "whatsapp", true)

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				contactID := ""
				if tt.contact {
					contactID = "c-" + util.RandomAlphaNumericString(10)
				}
				if tt.startOptOut {
					require.NoError(t, resources.OptOutRepo.OptOut(ctx, contactID, tt.channel, "STOP", "earlier"))
				}

				id := util.IDString()
				in := &notificationv1.Notification{
					Id: id, Type: tt.channel, Data: tt.text, Language: "en",
					Source: &commonv1.ContactLink{ContactId: contactID},
				}
				if tt.messageType != "" {
					in.Payload, _ = structpb.NewStruct(map[string]any{business.PayloadKeyMessageType: tt.messageType})
				}
				switch tt.route {
				case "", "rx":
					in.RouteId = routes["rx-"+tt.channel]
				case "tx":
					in.RouteId = routes["tx-whatsapp"]
				case "other-channel":
					in.RouteId = routes["rx-whatsapp"]
				case "deleted":
					in.RouteId = routes["deleted-whatsapp"]
				}
				callCtx := provider
				if tt.caller == "tenant" {
					callCtx = s.WithAuthClaims(ctx, providerTenant, providerPartition, "user-"+util.RandomAlphaNumericString(6))
				}
				_, err := resources.NotificationBusiness.QueueIn(callCtx, in)
				require.NoError(t, err)

				if contactID != "" {
					got, err := resources.OptOutRepo.OptedOut(ctx, contactID)
					require.NoError(t, err)
					require.Equal(t, tt.wantOptOut, got.Has(contactID, tt.channel))
				}

				// The inbound message is stored either way, marked when it was a keyword.
				require.Eventually(t, func() bool {
					n, getErr := resources.NotificationRepo.GetByID(ctx, id)
					if getErr != nil {
						return false
					}
					marker, _ := n.Payload[business.PayloadKeyOptOut].(string)
					return marker == tt.wantMarker
				}, 10*time.Second, 100*time.Millisecond)
			})
		}
	})
}

// A provider redelivering an old STOP after a later START must not opt the contact out
// again: a keyword message already stored is not applied twice.
func (s *OptOutTestSuite) TestRedeliveredStopDoesNotUndoStart() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		_, ctx, resources := s.CreateService(t, dep)
		provider := providerContext(ctx)
		rx := &models.Route{Name: "rx", Mode: models.RouteModeReceive, RouteType: "whatsapp", Uri: "mem://rx"}
		rx.GenID(provider)
		rx.TenantID, rx.PartitionID = providerTenant, providerPartition
		require.NoError(t, resources.RouteRepo.Create(provider, rx))
		contactID := "c-" + util.RandomAlphaNumericString(10)
		receive := func(id, text string) {
			_, err := resources.NotificationBusiness.QueueIn(provider, &notificationv1.Notification{
				Id: id, Type: "whatsapp", Data: text, Language: "en", Source: &commonv1.ContactLink{ContactId: contactID},
				RouteId: rx.GetID(),
			})
			require.NoError(t, err)
			require.Eventually(t, func() bool {
				_, getErr := resources.NotificationRepo.GetByID(ctx, id)
				return getErr == nil
			}, 10*time.Second, 100*time.Millisecond)
		}
		optedOut := func() bool {
			got, err := resources.OptOutRepo.OptedOut(ctx, contactID)
			require.NoError(t, err)
			return got.Has(contactID, "whatsapp")
		}

		stopID := util.IDString()
		receive(stopID, "STOP")
		require.True(t, optedOut())
		receive(util.IDString(), "START")
		require.False(t, optedOut())

		receive(stopID, "STOP") // redelivery
		require.False(t, optedOut(), "a redelivered STOP must not undo the later START")
	})
}

const (
	providerTenant    = "provider-tenant"
	providerPartition = "provider-partition"
)

// providerContext is a call from the WhatsApp integration's service account.
func providerContext(ctx context.Context) context.Context {
	claims := &security.AuthenticationClaims{TenantID: providerTenant, PartitionID: providerPartition,
		ServiceName: "service_notification_whatsapp", Roles: []string{security.ConstantSystemInternalRole}}
	claims.Subject = "service-notification-integration-whatsapp"
	return claims.ClaimsToContext(ctx)
}
