package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/integrations/whatsapp/config"
	"github.com/antinvestor/service-notification/apps/integrations/whatsapp/service/client"
	"github.com/antinvestor/service-notification/apps/integrations/whatsapp/service/internal/testsupport"
	"github.com/antinvestor/service-notification/pkg/utility"
	"github.com/stretchr/testify/require"
)

const (
	routeID   = "route-wa-rx"
	appSecret = "app-secret"
)

func newServer(t *testing.T, cfg *config.WhatsAppConfig, stub *testsupport.NotificationStub) *httptest.Server {
	t.Helper()
	return newServerWithProfile(t, cfg, stub, &testsupport.ProfileStub{})
}

func newServerWithProfile(t *testing.T, cfg *config.WhatsAppConfig, stub *testsupport.NotificationStub, profiles *testsupport.ProfileStub) *httptest.Server {
	t.Helper()
	settings := &testsupport.SettingsStub{Values: map[string]string{
		routeID: `{"access_token":"tok","phone_number_id":"555","app_secret":"` + appSecret + `","verify_token":"stored-verify"}`,
	}}
	cfg.SettingsIntegrationName = "WhatsApp"
	cfg.SettingsIntegrationID = "notification.whatsapp"
	cfg.GraphAPIURL = "http://graph.invalid"
	cfg.GraphAPIVersion = "v21.0"

	whatsAppCli := client.NewClient(cfg, nil, testsupport.NewSettingsClient(t, settings))
	senders := utility.NewSenderResolver(testsupport.NewProfileClient(t, profiles), time.Minute)
	ws := NewWebhookServer(cfg, testsupport.NewNotificationClient(t, stub), whatsAppCli, senders)
	srv := httptest.NewServer(ws.NewRouterV1())
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, srv *httptest.Server, route, body, signature string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/receive/notification/"+route, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	if signature != "" {
		req.Header.Set(client.SignatureHeader, signature)
	}
	resp, err := srv.Client().Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func TestVerifyHandshake(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		cfg        *config.WhatsAppConfig
		route      string
		query      string
		wantStatus int
		wantBody   string
	}{
		{name: "env token accepted", cfg: &config.WhatsAppConfig{VerifyToken: "env-verify", AppSecret: "x"}, route: routeID,
			query: "hub.mode=subscribe&hub.verify_token=env-verify&hub.challenge=12345", wantStatus: 200, wantBody: "12345"},
		{name: "stored token accepted", cfg: &config.WhatsAppConfig{}, route: routeID,
			query: "hub.mode=subscribe&hub.verify_token=stored-verify&hub.challenge=999", wantStatus: 200, wantBody: "999"},
		{name: "wrong token", cfg: &config.WhatsAppConfig{VerifyToken: "env-verify"}, route: routeID,
			query: "hub.mode=subscribe&hub.verify_token=nope&hub.challenge=1", wantStatus: 403},
		{name: "wrong mode", cfg: &config.WhatsAppConfig{VerifyToken: "env-verify"}, route: routeID,
			query: "hub.mode=unsubscribe&hub.verify_token=env-verify&hub.challenge=1", wantStatus: 403},
		{name: "unknown route and no env token", cfg: &config.WhatsAppConfig{}, route: "route-unknown",
			query: "hub.mode=subscribe&hub.verify_token=stored-verify&hub.challenge=1", wantStatus: 403},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := newServer(t, tt.cfg, &testsupport.NotificationStub{})
			resp, err := srv.Client().Get(srv.URL + "/receive/notification/" + tt.route + "?" + tt.query)
			require.NoError(t, err)
			defer func() { _ = resp.Body.Close() }()
			require.Equal(t, tt.wantStatus, resp.StatusCode)
			if tt.wantBody != "" {
				buf := make([]byte, 64)
				n, _ := resp.Body.Read(buf)
				require.Equal(t, tt.wantBody, string(buf[:n]))
			}
		})
	}
}

const inboundBody = `{
  "object": "whatsapp_business_account",
  "entry": [{"id": "WABA", "changes": [{"field": "messages", "value": {
    "messaging_product": "whatsapp",
    "metadata": {"display_phone_number": "254700000001", "phone_number_id": "555"},
    "contacts": [{"profile": {"name": "Asha"}, "wa_id": "254712345678"}],
    "messages": [
      {"from": "254712345678", "id": "wamid.IN1", "timestamp": "1725600000", "type": "text", "text": {"body": "Hi, balance?"}},
      {"from": "254712345678", "id": "wamid.IN2", "timestamp": "1725600001", "type": "image",
       "image": {"id": "media-9", "mime_type": "image/jpeg", "caption": "receipt"},
       "context": {"from": "254700000001", "id": "wamid.OUT0"}},
      {"from": "", "id": "wamid.BAD", "type": "text", "text": {"body": "no sender"}}
    ]
  }}]}]
}`

func TestReceiveInboundMessages(t *testing.T) {
	t.Parallel()

	stub := &testsupport.NotificationStub{}
	profiles := &testsupport.ProfileStub{}
	srv := newServerWithProfile(t, &config.WhatsAppConfig{}, stub, profiles)

	resp := post(t, srv, routeID, inboundBody, client.Sign(appSecret, []byte(inboundBody)))
	require.Equal(t, http.StatusOK, resp.StatusCode, "a bad item must not fail the whole delivery")

	received, statuses := stub.Snapshot()
	require.Empty(t, statuses)
	require.Len(t, received, 2)

	first := received[0]
	require.Equal(t, "whatsapp", first.GetType())
	require.Equal(t, routeID, first.GetRouteId())
	require.Equal(t, testsupport.ContactID("+254712345678"), first.GetSource().GetContactId(),
		"the sender is forwarded as a profile contact")
	require.Empty(t, first.GetSource().GetProfileId(), "an unlinked contact has no profile")
	require.Empty(t, first.GetSource().GetDetail(), "the number never leaves the integration")
	require.Nil(t, first.GetRecipient())
	require.Equal(t, "Hi, balance?", first.GetData())
	require.Regexp(t, `^wa_[0-9a-f]+$`, first.GetId())
	payload := first.GetPayload().AsMap()
	require.Equal(t, "wamid.IN1", payload[PayloadWamid])
	require.Equal(t, "text", payload[PayloadMessageType])
	require.Equal(t, "1725600000", payload[PayloadTimestamp])
	require.Equal(t, "Asha", payload[PayloadProfileName])
	require.Equal(t, "555", payload[PayloadPhoneNumberID])
	require.NotContains(t, first.String(), "254712345678", "no field carries the number")

	second := received[1]
	require.Equal(t, "receipt", second.GetData())
	payload = second.GetPayload().AsMap()
	require.Equal(t, "media-9", payload[PayloadMediaID])
	require.Equal(t, "image/jpeg", payload[PayloadMediaMimeType])
	require.Equal(t, "wamid.OUT0", payload[PayloadContextWamid])
	require.Equal(t, "image", payload[PayloadMessageType])
	require.NotEqual(t, first.GetId(), second.GetId())

	// Redelivery produces the same ids so the notification service can deduplicate,
	// and the sender comes from the cache.
	post(t, srv, routeID, inboundBody, client.Sign(appSecret, []byte(inboundBody)))
	again, _ := stub.Snapshot()
	require.Len(t, again, 4)
	require.Equal(t, first.GetId(), again[2].GetId())
	require.Equal(t, 1, profiles.Calls(), "the resolved sender is cached")
}

const replyBody = `{
  "object": "whatsapp_business_account",
  "entry": [{"id": "WABA", "changes": [{"field": "messages", "value": {
    "messaging_product": "whatsapp",
    "metadata": {"display_phone_number": "254700000001", "phone_number_id": "555"},
    "contacts": [{"profile": {"name": "Juma"}, "wa_id": "254733000111"}],
    "messages": [
      {"from": "254733000111", "id": "wamid.R1", "timestamp": "1725600100", "type": "interactive",
       "interactive": {"type": "button_reply", "button_reply": {"id": "menu.search", "title": "Search jobs"}},
       "context": {"from": "254700000001", "id": "wamid.MENU"}},
      {"from": "254733000111", "id": "wamid.R2", "timestamp": "1725600101", "type": "interactive",
       "interactive": {"type": "list_reply", "list_reply": {"id": "menu.matches", "title": "My matches", "description": "x"}}},
      {"from": "254733000111", "id": "wamid.R3", "timestamp": "1725600102", "type": "button",
       "button": {"text": "Yes", "payload": "alerts.on"}}
    ]
  }}]}]
}`

func TestReceiveRepliesAndLinkedSender(t *testing.T) {
	t.Parallel()

	stub := &testsupport.NotificationStub{}
	profiles := &testsupport.ProfileStub{Linked: map[string]string{testsupport.ContactID("+254733000111"): "profile-juma"}}
	srv := newServerWithProfile(t, &config.WhatsAppConfig{}, stub, profiles)

	resp := post(t, srv, routeID, replyBody, client.Sign(appSecret, []byte(replyBody)))
	require.Equal(t, http.StatusOK, resp.StatusCode)

	received, _ := stub.Snapshot()
	require.Len(t, received, 3)

	tests := []struct {
		idx       int
		wantData  string
		wantReply string
		wantType  string
	}{
		{0, "Search jobs", "menu.search", "interactive"},
		{1, "My matches", "menu.matches", "interactive"},
		{2, "Yes", "alerts.on", "button"},
	}
	for _, tt := range tests {
		n := received[tt.idx]
		require.Equal(t, tt.wantData, n.GetData())
		require.Equal(t, testsupport.ContactID("+254733000111"), n.GetSource().GetContactId())
		require.Equal(t, "profile-juma", n.GetSource().GetProfileId(), "a linked contact carries its profile")
		require.Equal(t, "PERSON", n.GetSource().GetProfileType())
		payload := n.GetPayload().AsMap()
		require.Equal(t, tt.wantReply, payload[PayloadReplyPayload])
		require.Equal(t, tt.wantType, payload[PayloadMessageType])
	}
	require.Equal(t, "wamid.MENU", received[0].GetPayload().AsMap()[PayloadContextWamid])
}

func TestReceiveRetriesTransientFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		breakIt func(stub *testsupport.NotificationStub, profiles *testsupport.ProfileStub)
		heal    func(stub *testsupport.NotificationStub, profiles *testsupport.ProfileStub)
	}{
		{name: "profile unavailable",
			breakIt: func(_ *testsupport.NotificationStub, p *testsupport.ProfileStub) {
				p.SetCreateErr(connect.NewError(connect.CodeUnavailable, "profile down"))
			},
			heal: func(_ *testsupport.NotificationStub, p *testsupport.ProfileStub) { p.SetCreateErr(nil) }},
		{name: "notification service unavailable",
			breakIt: func(s *testsupport.NotificationStub, _ *testsupport.ProfileStub) {
				s.SetReceiveErr(connect.NewError(connect.CodeUnavailable, "notification down"))
			},
			heal: func(s *testsupport.NotificationStub, _ *testsupport.ProfileStub) { s.SetReceiveErr(nil) }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			stub := &testsupport.NotificationStub{}
			profiles := &testsupport.ProfileStub{}
			srv := newServerWithProfile(t, &config.WhatsAppConfig{}, stub, profiles)

			tt.breakIt(stub, profiles)
			resp := post(t, srv, routeID, inboundBody, client.Sign(appSecret, []byte(inboundBody)))
			require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode, "Meta must redeliver, not drop the message")
			received, _ := stub.Snapshot()
			require.Empty(t, received)

			tt.heal(stub, profiles)
			resp = post(t, srv, routeID, inboundBody, client.Sign(appSecret, []byte(inboundBody)))
			require.Equal(t, http.StatusOK, resp.StatusCode)
			received, _ = stub.Snapshot()
			require.Len(t, received, 2)
		})
	}
}

func TestReceiveSkipsSenderProfileRejects(t *testing.T) {
	t.Parallel()

	body := `{"object":"whatsapp_business_account","entry":[{"id":"WABA","changes":[{"field":"messages","value":{
	  "metadata":{"display_phone_number":"254700000001","phone_number_id":"555"},
	  "messages":[{"from":"12","id":"wamid.SHORT","timestamp":"1","type":"text","text":{"body":"hi"}}]}}]}]}`
	stub := &testsupport.NotificationStub{}
	srv := newServer(t, &config.WhatsAppConfig{}, stub)

	resp := post(t, srv, routeID, body, client.Sign(appSecret, []byte(body)))
	require.Equal(t, http.StatusOK, resp.StatusCode, "a permanently unusable sender is not retried")
	received, _ := stub.Snapshot()
	require.Empty(t, received)
}

const statusPayload = `{
  "object": "whatsapp_business_account",
  "entry": [{"id": "WABA", "changes": [{"field": "messages", "value": {
    "messaging_product": "whatsapp",
    "metadata": {"display_phone_number": "254700000001", "phone_number_id": "555"},
    "statuses": [
      {"id": "wamid.S1", "status": "sent", "timestamp": "1", "recipient_id": "254712345678",
       "conversation": {"id": "conv-1", "origin": {"type": "utility"}}, "pricing": {"billable": true, "category": "utility"}},
      {"id": "wamid.S2", "status": "delivered", "timestamp": "2", "recipient_id": "254712345678"},
      {"id": "wamid.S3", "status": "read", "timestamp": "3", "recipient_id": "254712345678"},
      {"id": "wamid.S4", "status": "failed", "timestamp": "4", "recipient_id": "254712345678",
       "errors": [{"code": 131047, "title": "Re-engagement message", "message": "Re-engagement message", "error_data": {"details": "outside window"}}]},
      {"id": "wamid.S5", "status": "failed", "timestamp": "5", "recipient_id": "254712345678",
       "errors": [{"code": 131000, "title": "Something went wrong"}]},
      {"id": "wamid.S6", "status": "failed", "timestamp": "6", "recipient_id": "254712345678",
       "errors": [{"code": 131026, "title": "Message undeliverable"}]},
      {"id": "wamid.S7", "status": "failed", "timestamp": "7", "recipient_id": "254712345678",
       "errors": [{"code": 131050, "title": "User stopped marketing messages"}]},
      {"id": "wamid.UNKNOWN", "status": "delivered", "timestamp": "6", "recipient_id": "254712345678"}
    ]
  }}]}]
}`

func TestReceiveStatuses(t *testing.T) {
	t.Parallel()

	stub := &testsupport.NotificationStub{UnknownExternalIDs: map[string]bool{"wamid.UNKNOWN": true}}
	srv := newServer(t, &config.WhatsAppConfig{}, stub)

	resp := post(t, srv, routeID, statusPayload, client.Sign(appSecret, []byte(statusPayload)))
	require.Equal(t, http.StatusOK, resp.StatusCode)

	received, statuses := stub.Snapshot()
	require.Empty(t, received)
	require.Len(t, statuses, 7, "unknown external ids are ignored, not errors")

	byID := map[string]*commonv1.StatusUpdateRequest{}
	for _, s := range statuses {
		require.Empty(t, s.GetId(), "statuses resolve by external id only")
		byID[s.GetExternalId()] = s
	}

	require.Equal(t, commonv1.STATUS_IN_PROCESS, byID["wamid.S1"].GetStatus())
	require.Equal(t, commonv1.STATE_ACTIVE, byID["wamid.S1"].GetState())
	require.Equal(t, "conv-1", byID["wamid.S1"].GetExtras().AsMap()["conversation_id"])

	require.Equal(t, commonv1.STATUS_SUCCESSFUL, byID["wamid.S2"].GetStatus())
	require.Equal(t, commonv1.STATE_INACTIVE, byID["wamid.S2"].GetState())

	require.Equal(t, commonv1.STATUS_SUCCESSFUL, byID["wamid.S3"].GetStatus())
	require.Equal(t, true, byID["wamid.S3"].GetExtras().AsMap()["read"])

	failed := byID["wamid.S4"]
	require.Equal(t, commonv1.STATUS_FAILED, failed.GetStatus())
	require.Equal(t, "sms", failed.GetExtras().AsMap()["fallback_channel"])
	require.Equal(t, float64(131047), failed.GetExtras().AsMap()["error_code"])

	require.Equal(t, commonv1.STATUS_FAILED, byID["wamid.S5"].GetStatus())
	require.Nil(t, byID["wamid.S5"].GetExtras().AsMap()["fallback_channel"])

	require.Equal(t, "sms", byID["wamid.S6"].GetExtras().AsMap()["fallback_channel"], "not on WhatsApp falls back to SMS")
	require.Equal(t, commonv1.STATUS_FAILED, byID["wamid.S7"].GetStatus())
	require.Nil(t, byID["wamid.S7"].GetExtras().AsMap()["fallback_channel"], "a marketing opt-out never falls back")

	for id, s := range byID {
		require.NotContains(t, s.GetExtras().String(), "254712345678", "status %s extras must not hold the number", id)
	}
}

func TestReceiveRejectsBadRequests(t *testing.T) {
	t.Parallel()

	stub := &testsupport.NotificationStub{}
	srv := newServer(t, &config.WhatsAppConfig{}, stub)

	resp := post(t, srv, routeID, inboundBody, "")
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode, "missing signature")

	resp = post(t, srv, routeID, inboundBody, client.Sign("wrong", []byte(inboundBody)))
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode, "wrong signature")

	resp = post(t, srv, routeID, `{"object":`, client.Sign(appSecret, []byte(`{"object":`)))
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, "malformed json")

	received, statuses := stub.Snapshot()
	require.Empty(t, received)
	require.Empty(t, statuses)
}

func TestReceiveRefusedWhenNoSecretConfigured(t *testing.T) {
	t.Parallel()

	stub := &testsupport.NotificationStub{}
	srv := newServer(t, &config.WhatsAppConfig{}, stub)

	// A route with no stored credentials and no env secret cannot verify a
	// delivery: signed or not, it is refused and nothing is forwarded.
	resp := post(t, srv, "route-dev", inboundBody, "")
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	resp = post(t, srv, "route-dev", inboundBody, client.Sign("guess", []byte(inboundBody)))
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	received, statuses := stub.Snapshot()
	require.Empty(t, received)
	require.Empty(t, statuses)
}

// Two numbers of one Meta app share its one webhook: each message goes to the receive
// route of the number it was sent to (metadata.phone_number_id), whatever URL Meta
// called; a number with no route is dropped.
func TestReceiveRoutesByPhoneNumber(t *testing.T) {
	t.Parallel()

	body := `{"object":"whatsapp_business_account","entry":[{"id":"WABA","changes":[
	  {"field":"messages","value":{"messaging_product":"whatsapp","metadata":{"display_phone_number":"254700000001","phone_number_id":"111"},
	    "messages":[{"from":"254712345678","id":"wamid.A","timestamp":"1725600000","type":"text","text":{"body":"hi"}}]}},
	  {"field":"messages","value":{"messaging_product":"whatsapp","metadata":{"display_phone_number":"254700000002","phone_number_id":"222"},
	    "messages":[{"from":"254712345679","id":"wamid.B","timestamp":"1725600001","type":"text","text":{"body":"kazi"}}]}},
	  {"field":"messages","value":{"messaging_product":"whatsapp","metadata":{"display_phone_number":"254700000003","phone_number_id":"999"},
	    "messages":[{"from":"254712345670","id":"wamid.C","timestamp":"1725600002","type":"text","text":{"body":"?"}}]}}
	]}]}`

	stub := &testsupport.NotificationStub{}
	cfg := &config.WhatsAppConfig{AppSecret: "shared-secret", ReceiveRoutes: "111=route-rx-platform, 222=route-rx-stawicv"}
	srv := newServer(t, cfg, stub)

	resp := post(t, srv, "route-rx-platform", body, client.Sign("shared-secret", []byte(body)))
	require.Equal(t, http.StatusOK, resp.StatusCode)
	received, _ := stub.Snapshot()
	routes := map[string]string{}
	for _, n := range received {
		routes[n.GetPayload().AsMap()["wamid"].(string)] = n.GetRouteId()
	}
	require.Equal(t, map[string]string{"wamid.A": "route-rx-platform", "wamid.B": "route-rx-stawicv"}, routes,
		"each number's message goes to its own route; an unknown number is dropped")

	// Without a map the URL's route is used, as before.
	legacy := &testsupport.NotificationStub{}
	srv2 := newServer(t, &config.WhatsAppConfig{AppSecret: "shared-secret"}, legacy)
	resp = post(t, srv2, "route-url", body, client.Sign("shared-secret", []byte(body)))
	require.Equal(t, http.StatusOK, resp.StatusCode)
	received, _ = legacy.Snapshot()
	require.Len(t, received, 3)
	for _, n := range received {
		require.Equal(t, "route-url", n.GetRouteId())
	}
}
