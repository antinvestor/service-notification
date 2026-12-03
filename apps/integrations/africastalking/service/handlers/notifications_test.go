package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/service-notification/apps/integrations/africastalking/config"
	"github.com/antinvestor/service-notification/apps/integrations/africastalking/service/client"
	"github.com/antinvestor/service-notification/pkg/utility"
	"github.com/stretchr/testify/require"
)

type profileStub struct {
	profilev1connect.UnimplementedProfileServiceHandler
	mu      sync.Mutex
	err     error
	linked  map[string]string
	creates int
}

func (p *profileStub) createCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.creates
}

func (p *profileStub) setErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.err = err
}

func (p *profileStub) CreateContact(_ context.Context, req *profilev1.CreateContactRequest) (*profilev1.CreateContactResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.creates++
	if p.err != nil {
		return nil, p.err
	}
	if len(req.GetContact()) < 8 {
		return nil, connect.NewError(connect.CodeInvalidArgument, "not a contact")
	}
	return &profilev1.CreateContactResponse{Data: &profilev1.ContactObject{Id: "contact-sms-1", Type: profilev1.ContactType_MSISDN}}, nil
}

func (p *profileStub) GetByContact(_ context.Context, req *profilev1.GetByContactRequest) (*profilev1.GetByContactResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return &profilev1.GetByContactResponse{Data: &profilev1.ProfileObject{Id: p.linked[req.GetContact()], Type: profilev1.ProfileType_PERSON}}, nil
}

type notificationStub struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	mu       sync.Mutex
	received []*notificationv1.Notification
}

func (s *notificationStub) Receive(_ context.Context, req *notificationv1.ReceiveRequest, stream notificationv1connect.NotificationServiceReceiveServerStream) error {
	s.mu.Lock()
	s.received = append(s.received, req.GetData()...)
	s.mu.Unlock()
	return stream.Send(&notificationv1.ReceiveResponse{Data: []*commonv1.StatusResponse{{State: commonv1.STATE_CREATED}}})
}

func (s *notificationStub) snapshot() []*notificationv1.Notification {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*notificationv1.Notification(nil), s.received...)
}

func serve(t *testing.T, register func(*connect.Server)) (*http.Client, string) {
	t.Helper()
	mux := http.NewServeMux()
	server := connect.NewServer()
	register(server)
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.Client(), srv.URL
}

func newATServer(t *testing.T, profiles *profileStub, notifications *notificationStub) *httptest.Server {
	t.Helper()
	pc, pu := serve(t, func(s *connect.Server) { profilev1connect.RegisterProfileServiceHandler(s, profiles) })
	nc, nu := serve(t, func(s *connect.Server) { notificationv1connect.RegisterNotificationServiceHandler(s, notifications) })
	profileCli := profilev1connect.NewProfileServiceClient(connect.NewClient(connecthttp.NewTransport(pc, pu)))
	notificationCli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(nc, nu)))

	atCli, err := client.NewClient(&config.AfricasTalkingConfig{}, profileCli, nil)
	require.NoError(t, err)
	server := NewATServer(profileCli, notificationCli, atCli, utility.NewSenderResolver(profileCli, time.Minute))
	server.CallbackToken = testCallbackToken
	srv := httptest.NewServer(server.NewRouterV1())
	t.Cleanup(srv.Close)
	return srv
}

const testCallbackToken = "at-callback-secret"

func postJSON(t *testing.T, srv *httptest.Server, body string) int {
	t.Helper()
	return postJSONWithToken(t, srv, body, testCallbackToken)
}

func postJSONWithToken(t *testing.T, srv *httptest.Server, body, token string) int {
	t.Helper()
	resp, err := srv.Client().Post(srv.URL+"/receive/notification/route-sms-rx?token="+token, "application/json", strings.NewReader(body))
	require.NoError(t, err)
	_ = resp.Body.Close()
	return resp.StatusCode
}

const incomingSMS = `{"id":"at-msg-1","from":"+254712345678","to":"22384","text":"STOP","date":"2026-12-03 10:00:00","linkId":"l1"}`

func TestIncomingSMSForwardsSenderContact(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		linked      map[string]string
		wantProfile string
	}{
		{name: "unlinked contact", wantProfile: ""},
		{name: "linked contact", linked: map[string]string{"contact-sms-1": "profile-9"}, wantProfile: "profile-9"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			notifications := &notificationStub{}
			srv := newATServer(t, &profileStub{linked: tt.linked}, notifications)

			require.Equal(t, http.StatusOK, postJSON(t, srv, incomingSMS))

			got := notifications.snapshot()
			require.Len(t, got, 1)
			n := got[0]
			require.Equal(t, "sms", n.GetType())
			require.Equal(t, "STOP", n.GetData())
			require.Equal(t, "contact-sms-1", n.GetSource().GetContactId())
			require.Equal(t, tt.wantProfile, n.GetSource().GetProfileId())
			require.Empty(t, n.GetSource().GetDetail())
			require.Equal(t, inboundNotificationID("at-msg-1"), n.GetId())
			require.NotContains(t, n.String(), "254712345678", "the sender's number is not forwarded")
			require.Equal(t, "at-msg-1", n.GetPayload().AsMap()["provider_message_id"])
		})
	}
}

func TestIncomingSMSSenderFailures(t *testing.T) {
	t.Parallel()

	profiles := &profileStub{}
	notifications := &notificationStub{}
	srv := newATServer(t, profiles, notifications)

	profiles.setErr(connect.NewError(connect.CodeUnavailable, "down"))
	require.Equal(t, http.StatusInternalServerError, postJSON(t, srv, incomingSMS), "transient failure asks for redelivery")
	require.Empty(t, notifications.snapshot())

	profiles.setErr(nil)
	require.Equal(t, http.StatusBadRequest, postJSON(t, srv, `{"id":"at-2","from":"+12","to":"22384","text":"hi"}`),
		"a sender profile rejects is not retried")
	require.Empty(t, notifications.snapshot())

	require.Equal(t, http.StatusOK, postJSON(t, srv, incomingSMS))
	require.Len(t, notifications.snapshot(), 1)
}

// Africa's Talking does not sign callbacks: the callback URL carries a secret, and a
// callback without the right one (or any callback when none is configured) is refused
// before it can create contacts or change opt-outs.
func TestCallbackTokenRequired(t *testing.T) {
	t.Parallel()

	profiles := &profileStub{}
	notifications := &notificationStub{}
	srv := newATServer(t, profiles, notifications)
	require.Equal(t, http.StatusUnauthorized, postJSONWithToken(t, srv, incomingSMS, ""))
	require.Equal(t, http.StatusUnauthorized, postJSONWithToken(t, srv, incomingSMS, "wrong"))
	require.Empty(t, notifications.snapshot())
	require.Zero(t, profiles.createCalls(), "no contact is created for an unauthenticated callback")

	pc, pu := serve(t, func(s *connect.Server) { profilev1connect.RegisterProfileServiceHandler(s, profiles) })
	profileCli := profilev1connect.NewProfileServiceClient(connect.NewClient(connecthttp.NewTransport(pc, pu)))
	atCli, err := client.NewClient(&config.AfricasTalkingConfig{}, profileCli, nil)
	require.NoError(t, err)
	unconfigured := httptest.NewServer(NewATServer(profileCli, nil, atCli, utility.NewSenderResolver(profileCli, time.Minute)).NewRouterV1())
	t.Cleanup(unconfigured.Close)
	require.Equal(t, http.StatusServiceUnavailable, postJSONWithToken(t, unconfigured, incomingSMS, "anything"))
	require.Zero(t, profiles.createCalls())
}
