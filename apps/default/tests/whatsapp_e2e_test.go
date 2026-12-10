package tests

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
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
	"buf.build/gen/go/antinvestor/settingz/connectrpc/go/v2/settings/v1/settingsv1connect"
	settingsv1 "buf.build/gen/go/antinvestor/settingz/protocolbuffers/go/settings/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/events"
	"github.com/antinvestor/service-notification/apps/default/service/handlers"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	waconfig "github.com/antinvestor/service-notification/apps/integrations/whatsapp/config"
	waclient "github.com/antinvestor/service-notification/apps/integrations/whatsapp/service/client"
	wahandlers "github.com/antinvestor/service-notification/apps/integrations/whatsapp/service/handlers"
	waqueue "github.com/antinvestor/service-notification/apps/integrations/whatsapp/service/queue"
	pkgevents "github.com/antinvestor/service-notification/pkg/events"
	"github.com/antinvestor/service-notification/pkg/utility"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

// Seeded by migrations/0001: a partition with transceive sms and email routes.
const (
	e2eTenantID    = "c2f4j7au6s7f91uqnojg"
	e2ePartitionID = "c2f4j7au6s7f91uqnokg"
	e2eAppSecret   = "e2e-app-secret"
	e2eWait        = 20 * time.Second
	e2eTick        = 100 * time.Millisecond
)

// WhatsAppE2ESuite runs the WhatsApp integration (signed webhook, queue worker) against
// the real notification core (Postgres, events, routing, opt-outs) with a fake Meta
// Graph API and fake profile/settings services.
type WhatsAppE2ESuite struct {
	BaseTestSuite
}

func TestWhatsAppE2ESuite(t *testing.T) {
	suite.Run(t, new(WhatsAppE2ESuite))
}

// contactProfile mimics profile's contact semantics for the integration: CreateContact
// is get-or-create of a standalone contact; GetByContact returns a synthetic profile
// without an id for an unlinked contact.
type contactProfile struct {
	profilev1connect.UnimplementedProfileServiceHandler
	mu      sync.Mutex
	numbers map[string]string
}

func e2eContactID(number string) string {
	sum := sha256.Sum256([]byte(number))
	return "ct" + hex.EncodeToString(sum[:])[:18]
}

func (p *contactProfile) CreateContact(_ context.Context, req *profilev1.CreateContactRequest) (*profilev1.CreateContactResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	id := e2eContactID(req.GetContact())
	p.numbers[id] = req.GetContact()
	return &profilev1.CreateContactResponse{Data: &profilev1.ContactObject{Id: id, Type: profilev1.ContactType_MSISDN, Detail: req.GetContact()}}, nil
}

func (p *contactProfile) GetByContact(_ context.Context, req *profilev1.GetByContactRequest) (*profilev1.GetByContactResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	number, ok := p.numbers[req.GetContact()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "no contact")
	}
	return &profilev1.GetByContactResponse{Data: &profilev1.ProfileObject{Type: profilev1.ProfileType_PERSON,
		Contacts: []*profilev1.ContactObject{{Id: req.GetContact(), Type: profilev1.ContactType_MSISDN, Detail: number}}}}, nil
}

type fixedSettings struct {
	settingsv1connect.UnimplementedSettingsServiceHandler
	values map[string]string
}

func (s *fixedSettings) Get(_ context.Context, req *settingsv1.GetRequest) (*settingsv1.GetResponse, error) {
	v, ok := s.values[req.GetKey().GetName()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "no setting")
	}
	return &settingsv1.GetResponse{Data: &settingsv1.SettingObject{Key: req.GetKey(), Value: v}}, nil
}

// metaGraph is the fake Graph API: it accepts sends with sequential wamids, and fails
// sends to numbers listed in notOnWhatsApp with 131026.
type metaGraph struct {
	mu            sync.Mutex
	sent          []map[string]any
	notOnWhatsApp map[string]bool
	// failCode makes sends to a number fail with that Meta error code.
	failCode map[string]int
}

func (g *metaGraph) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	g.mu.Lock()
	g.sent = append(g.sent, body)
	n := len(g.sent)
	unreachable := g.notOnWhatsApp[fmt.Sprint(body["to"])]
	failCode := g.failCode[fmt.Sprint(body["to"])]
	g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if failCode != 0 {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"error":{"message":"failure %d","code":%d}}`, failCode, failCode)
		return
	}
	if unreachable {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Receiver is incapable of receiving this message","code":131026}}`))
		return
	}
	_, _ = fmt.Fprintf(w, `{"messages":[{"id":"wamid.OUT%d"}],"contacts":[{"wa_id":%q}]}`, n, body["to"])
}

func (g *metaGraph) count() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.sent)
}

func (g *metaGraph) at(i int) map[string]any {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.sent[i]
}

// rxSink stands in for the consuming product on the rx route's queue.
type rxSink struct {
	mu       sync.Mutex
	messages []*notificationv1.Notification
}

func (s *rxSink) Handle(_ context.Context, _ map[string]string, payload []byte) error {
	n := &notificationv1.Notification{}
	if err := proto.Unmarshal(payload, n); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, n)
	return nil
}

func (s *rxSink) byWamid(wamid string) *notificationv1.Notification {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, n := range s.messages {
		if n.GetPayload().AsMap()["wamid"] == wamid {
			return n
		}
	}
	return nil
}

// statusForwarder is the integration's status event: it reports to the core over Connect.
type statusForwarder struct {
	handler *pkgevents.NotificationStatusUpdate
}

func (f statusForwarder) Emit(ctx context.Context, name string, payload any) error {
	if name != pkgevents.NotificationStatusUpdateEvent {
		return nil
	}
	return f.handler.Execute(ctx, payload)
}

type e2eEnv struct {
	ctx      context.Context
	res      *ServiceResources
	webhook  *httptest.Server
	graph    *metaGraph
	sink     *rxSink
	notifCli notificationv1connect.NotificationServiceClient
	txRoute  string
	rxRoute  string
}

func serveConnect(t *testing.T, mux *http.ServeMux) string {
	t.Helper()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// e2eOptions shape the environment: restricted runs the core as a role row-level
// security applies to (as deployed); routeTenant/routePartition put the WhatsApp routes
// in a partition other than the integration's (production: the integration's service
// account is in the platform root, the routes in a product partition).
type e2eOptions struct {
	restricted                  bool
	routeTenant, routePartition string
}

func (s *WhatsAppE2ESuite) setup(t *testing.T, dep *definition.DependencyOption) *e2eEnv {
	return s.setupWith(t, dep, e2eOptions{})
}

func (s *WhatsAppE2ESuite) setupWith(t *testing.T, dep *definition.DependencyOption, opts e2eOptions) *e2eEnv {
	var svc *frame.Service
	var ctx context.Context
	var res *ServiceResources
	if opts.restricted {
		svc, ctx, res, _ = s.CreateRestrictedService(t, dep)
	} else {
		svc, ctx, res = s.CreateService(t, dep)
	}
	if opts.routeTenant == "" {
		opts.routeTenant, opts.routePartition = e2eTenantID, e2ePartitionID
	}

	// The WhatsApp integration's service account: only it may record STOP/START.
	claims := &security.AuthenticationClaims{TenantID: e2eTenantID, PartitionID: e2ePartitionID,
		ServiceName: "service_notification_whatsapp", Roles: []string{security.ConstantSystemInternalRole}}
	claims.Subject = "integration-whatsapp"
	ctx = claims.ClaimsToContext(ctx)

	env := &e2eEnv{ctx: ctx, res: res, graph: &metaGraph{notOnWhatsApp: map[string]bool{}, failCode: map[string]int{}}, sink: &rxSink{}}
	qMan := svc.QueueManager()
	suffix := strings.ToLower(util.RandomAlphaNumericString(8))

	addRoute := func(mode, uri string) string {
		route := &models.Route{Name: "wa " + mode, Mode: mode, RouteType: models.RouteTypeWhatsAppForm, Uri: uri}
		route.GenID(ctx)
		route.TenantID, route.PartitionID = opts.routeTenant, opts.routePartition
		require.NoError(t, res.RouteRepo.Create(repository.SystemScope(ctx, "e2e routes"), route))
		return route.GetID()
	}
	rxTopic, txTopic := "mem://wa-rx-"+suffix, "mem://wa-tx-"+suffix
	env.rxRoute = addRoute(models.RouteModeReceive, rxTopic)
	env.txRoute = addRoute(models.RouteModeTransmit, txTopic)
	// The SMS route WhatsApp failures fall back to (an SMS provider is deployed).
	smsRoute := &models.Route{Name: "sms tx", Mode: models.RouteModeTransmit, RouteType: models.RouteTypeSMSForm,
		Uri: "mem://sms-tx-" + suffix}
	smsRoute.GenID(ctx)
	smsRoute.TenantID, smsRoute.PartitionID = opts.routeTenant, opts.routePartition
	require.NoError(t, res.RouteRepo.Create(repository.SystemScope(ctx, "e2e routes"), smsRoute))

	// The core's Connect API; every call carries the integration's internal claims.
	coreMux := http.NewServeMux()
	server := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(server, handlers.NewNotificationServer(svc.WorkManager(), res.NotificationBusiness))
	connecthttp.Mount(coreMux, server)
	coreSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		coreMux.ServeHTTP(w, r.WithContext(claims.ClaimsToContext(r.Context())))
	}))
	t.Cleanup(coreSrv.Close)
	env.notifCli = notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(coreSrv.Client(), coreSrv.URL)))

	profileMux := http.NewServeMux()
	profileServer := connect.NewServer()
	profilev1connect.RegisterProfileServiceHandler(profileServer, &contactProfile{numbers: map[string]string{}})
	settingsv1connect.RegisterSettingsServiceHandler(profileServer, &fixedSettings{values: map[string]string{
		env.txRoute: `{"access_token":"tok","phone_number_id":"555"}`,
	}})
	connecthttp.Mount(profileMux, profileServer)
	peerURL := serveConnect(t, profileMux)
	peerTransport := connecthttp.NewTransport(http.DefaultClient, peerURL)
	profileCli := profilev1connect.NewProfileServiceClient(connect.NewClient(peerTransport))
	settingsCli := settingsv1connect.NewSettingsServiceClient(connect.NewClient(peerTransport))

	graphSrv := httptest.NewServer(env.graph)
	t.Cleanup(graphSrv.Close)

	cfg := &waconfig.WhatsAppConfig{AppSecret: e2eAppSecret, VerifyToken: "verify", GraphAPIURL: graphSrv.URL,
		GraphAPIVersion: "v21.0", RequestTimeoutSeconds: 5, SettingsIntegrationName: "WhatsApp", SettingsIntegrationID: "x"}
	waCli := waclient.NewClient(cfg, profileCli, settingsCli)
	ws := wahandlers.NewWebhookServer(cfg, env.notifCli, waCli, utility.NewSenderResolver(profileCli, time.Minute))
	env.webhook = httptest.NewServer(ws.NewRouterV1())
	t.Cleanup(env.webhook.Close)

	// The consuming product on the rx queue, and the WhatsApp worker on the tx queue.
	require.NoError(t, qMan.AddPublisher(ctx, "rx-owner-"+suffix, rxTopic))
	require.NoError(t, qMan.AddSubscriber(ctx, "rx-sink-"+suffix, rxTopic, env.sink))
	require.NoError(t, qMan.AddPublisher(ctx, "tx-owner-"+suffix, txTopic))
	worker := waqueue.NewMessageToSend(statusForwarder{handler: pkgevents.NewNotificationStatusUpdate(ctx, env.notifCli)}, waCli)
	require.NoError(t, qMan.AddSubscriber(ctx, "tx-worker-"+suffix, txTopic, worker))
	return env
}

func (env *e2eEnv) postWebhook(t *testing.T, body string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, env.webhook.URL+"/receive/notification/"+env.rxRoute, strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set(waclient.SignatureHeader, waclient.Sign(e2eAppSecret, []byte(body)))
	resp, err := env.webhook.Client().Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

func inboundText(from, wamid, text string) string {
	return fmt.Sprintf(`{"object":"whatsapp_business_account","entry":[{"id":"WABA","changes":[{"field":"messages","value":{
	  "messaging_product":"whatsapp","metadata":{"display_phone_number":"254700000001","phone_number_id":"555"},
	  "contacts":[{"profile":{"name":"Wanjiku"},"wa_id":%q}],
	  "messages":[{"from":%q,"id":%q,"timestamp":"1764750000","type":"text","text":{"body":%q}}]}}]}]}`, from, from, wamid, text)
}

func statusEvent(wamid, status string, errCode int) string {
	errs := ""
	if errCode != 0 {
		errs = fmt.Sprintf(`,"errors":[{"code":%d,"title":"failure %d"}]`, errCode, errCode)
	}
	return fmt.Sprintf(`{"object":"whatsapp_business_account","entry":[{"id":"WABA","changes":[{"field":"messages","value":{
	  "messaging_product":"whatsapp","metadata":{"display_phone_number":"254700000001","phone_number_id":"555"},
	  "statuses":[{"id":%q,"status":%q,"timestamp":"1764750100","recipient_id":"254711000001"%s}]}}]}]}`, wamid, status, errs)
}

// send queues an outbound WhatsApp notification through the core's Send API.
func (env *e2eEnv) send(t *testing.T, n *notificationv1.Notification) string {
	t.Helper()
	n.AutoRelease = true
	n.Language = "en"
	stream, err := env.notifCli.Send(env.ctx, &notificationv1.SendRequest{Data: []*notificationv1.Notification{n}})
	require.NoError(t, err)
	defer func() { _ = stream.Close() }()
	resp, err := stream.Receive()
	require.NoError(t, err)
	id := resp.GetData()[0].GetId()
	require.NotEmpty(t, id)
	return id
}

func (env *e2eEnv) status(t *testing.T, id string) *models.NotificationStatus {
	t.Helper()
	n, err := env.res.NotificationRepo.GetByID(env.ctx, id)
	if err != nil || n.StatusID == "" {
		return nil
	}
	st, err := env.res.NotificationStatusRepo.GetByID(env.ctx, n.StatusID)
	if err != nil {
		return nil
	}
	return st
}

func (env *e2eEnv) waitStatus(t *testing.T, id string, want commonv1.STATUS) *models.NotificationStatus {
	t.Helper()
	var st *models.NotificationStatus
	require.Eventually(t, func() bool {
		st = env.status(t, id)
		return st != nil && commonv1.STATUS(st.Status) == want
	}, e2eWait, e2eTick, "notification %s never reached %s", id, want)
	return st
}

// waitExternalID waits until the worker's acceptance report stamped Meta's message id
// on the notification (its QUEUED report is history behind the core's IN_PROCESS).
func (env *e2eEnv) waitExternalID(t *testing.T, id, wamid string) {
	t.Helper()
	require.Eventually(t, func() bool {
		n, err := env.res.NotificationRepo.GetByID(env.ctx, id)
		return err == nil && n.ExternalID == wamid
	}, e2eWait, e2eTick, "notification %s never got external id %s", id, wamid)
}

func (env *e2eEnv) waitGraph(t *testing.T, count int) map[string]any {
	t.Helper()
	require.Eventually(t, func() bool { return env.graph.count() >= count }, e2eWait, e2eTick, "Meta received %d sends", env.graph.count())
	return env.graph.at(count - 1)
}

func (env *e2eEnv) waitInbound(t *testing.T, wamid string) *notificationv1.Notification {
	t.Helper()
	var n *notificationv1.Notification
	require.Eventually(t, func() bool { n = env.sink.byWamid(wamid); return n != nil }, e2eWait, e2eTick,
		"inbound %s never reached the rx route's consumer", wamid)
	return n
}

func (s *WhatsAppE2ESuite) Test_ConversationOptOutAndStatuses() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		env := s.setup(t, dep)
		const seeker = "254711000001"
		contactID := e2eContactID("+" + seeker)

		// 1. Inbound: the consumer gets the sender as a contact id, never the number.
		env.postWebhook(t, inboundText(seeker, "wamid.IN-HI", "Habari"))
		hi := env.waitInbound(t, "wamid.IN-HI")
		require.Equal(t, contactID, hi.GetSource().GetContactId())
		require.Empty(t, hi.GetSource().GetProfileId(), "the contact is not linked to a profile")
		require.Equal(t, "Habari", hi.GetData())
		require.Equal(t, "Wanjiku", hi.GetPayload().AsMap()["profile_name"])
		require.NotContains(t, hi.String(), seeker)

		// 2. Reply with an interactive list to the unlinked contact: Meta receives it.
		menu, err := structpb.NewStruct(map[string]any{waclient.PayloadKeyInteractive: map[string]any{
			"type": "list", "body": "Karibu! Chagua:", "button": "Menyu",
			"sections": []any{map[string]any{"rows": []any{
				map[string]any{"id": "menu.search", "title": "Tafuta kazi"},
				map[string]any{"id": "menu.help", "title": "Msaada"},
			}}},
		}})
		require.NoError(t, err)
		replyID := env.send(t, &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ContactId: contactID}, Type: "whatsapp", ParentId: hi.GetId(),
			Data: "1 Tafuta kazi\n2 Msaada", Payload: menu,
		})
		sent := env.waitGraph(t, 1)
		require.Equal(t, seeker, sent["to"])
		require.Equal(t, "interactive", sent["type"])
		require.Equal(t, "Menyu", sent["interactive"].(map[string]any)["action"].(map[string]any)["button"])

		// 3. Delivery statuses move the reply through the core by Meta's message id.
		env.waitExternalID(t, replyID, "wamid.OUT1")
		env.postWebhook(t, statusEvent("wamid.OUT1", "sent", 0))
		env.waitStatus(t, replyID, commonv1.STATUS_IN_PROCESS)
		env.postWebhook(t, statusEvent("wamid.OUT1", "delivered", 0))
		env.waitStatus(t, replyID, commonv1.STATUS_SUCCESSFUL)
		env.postWebhook(t, statusEvent("wamid.OUT1", "read", 0))
		read := env.waitStatus(t, replyID, commonv1.STATUS_SUCCESSFUL)
		require.Eventually(t, func() bool {
			st := env.status(t, replyID)
			return st != nil && st.Extra.GetString("status") == "read"
		}, e2eWait, e2eTick, "the read report is recorded (last: %v)", read.Extra)

		// 4. STOP: recorded platform-wide, and still delivered to the consumer marked.
		env.postWebhook(t, inboundText(seeker, "wamid.IN-STOP", "Stop"))
		stop := env.waitInbound(t, "wamid.IN-STOP")
		require.Equal(t, "opt_out", stop.GetPayload().AsMap()[business.PayloadKeyOptOut])
		optOuts, err := env.res.OptOutRepo.OptedOut(env.ctx, contactID)
		require.NoError(t, err)
		require.True(t, optOuts.Has(contactID, "whatsapp"))

		// 5. A business-initiated message to the opted-out channel fails, no fallback.
		alertID := env.send(t, &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ContactId: contactID}, Type: "whatsapp", Data: "3 new jobs",
		})
		failed := env.waitStatus(t, alertID, commonv1.STATUS_FAILED)
		require.Equal(t, events.StepOptOut, failed.Extra.GetString("step"))
		require.Equal(t, 1, env.graph.count(), "nothing reached Meta")

		// 6. The confirmation reply to the STOP itself is allowed (customer-service window).
		confirmID := env.send(t, &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ContactId: contactID}, Type: "whatsapp", ParentId: stop.GetId(),
			Data: "Umejiondoa. Tuma START kurejea.",
		})
		confirm := env.waitGraph(t, 2)
		require.Equal(t, "Umejiondoa. Tuma START kurejea.", confirm["text"].(map[string]any)["body"])
		env.waitExternalID(t, confirmID, "wamid.OUT2")

		// 7. START removes the opt-out; messages flow again.
		env.postWebhook(t, inboundText(seeker, "wamid.IN-START", "START"))
		start := env.waitInbound(t, "wamid.IN-START")
		require.Equal(t, "opt_in", start.GetPayload().AsMap()[business.PayloadKeyOptOut])
		againID := env.send(t, &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ContactId: contactID}, Type: "whatsapp", Data: "Welcome back",
		})
		env.waitGraph(t, 3)
		env.waitExternalID(t, againID, "wamid.OUT3")

		// 8. A delivery failure 131026 (not on WhatsApp) retries once over SMS.
		env.postWebhook(t, statusEvent("wamid.OUT3", "failed", 131026))
		env.waitStatus(t, againID, commonv1.STATUS_FAILED)
		child := waitChild(t, env, againID)
		require.Equal(t, models.RouteTypeSMSForm, child.NotificationType)
		require.Equal(t, contactID, child.RecipientContactID)

		// 9. 131050 (stopped marketing messages) is final: no SMS retry.
		lastID := env.send(t, &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ContactId: contactID}, Type: "whatsapp", Data: "Offer",
		})
		env.waitGraph(t, 4)
		env.waitExternalID(t, lastID, "wamid.OUT4")
		env.postWebhook(t, statusEvent("wamid.OUT4", "failed", 131050))
		env.waitStatus(t, lastID, commonv1.STATUS_FAILED)
		time.Sleep(time.Second)
		require.Nil(t, findChildOf(t, env, lastID), "no fallback after a marketing opt-out")
	})
}

// A send the worker cannot deliver because the number is not on WhatsApp (131026 at
// send time) falls back to SMS through the core.
func (s *WhatsAppE2ESuite) Test_SendTimeNotOnWhatsAppFallsBackToSMS() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		env := s.setup(t, dep)
		const number = "254722000002"
		env.graph.mu.Lock()
		env.graph.notOnWhatsApp[number] = true
		env.graph.mu.Unlock()

		// The contact exists because the person texted before.
		env.postWebhook(t, inboundText(number, "wamid.IN-X", "hi"))
		in := env.waitInbound(t, "wamid.IN-X")

		id := env.send(t, &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ContactId: in.GetSource().GetContactId()}, Type: "whatsapp", Data: "Hello",
		})
		failed := env.waitStatus(t, id, commonv1.STATUS_FAILED)
		require.Equal(t, "sms", failed.Extra.GetString(models.StatusExtraFallbackChannel))
		child := waitChild(t, env, id)
		require.Equal(t, models.RouteTypeSMSForm, child.NotificationType)
	})
}

func findChildOf(t *testing.T, env *e2eEnv, parentID string) *models.Notification {
	t.Helper()
	// require.Never may still be polling when the test ends and its context is cancelled.
	if env.ctx.Err() != nil {
		return nil
	}
	query := data.NewSearchQuery(data.WithSearchFiltersAndByValue(map[string]any{"parent_id = ?": parentID}))
	results, err := env.res.NotificationRepo.Search(env.ctx, query)
	if err != nil && env.ctx.Err() != nil {
		return nil
	}
	require.NoError(t, err)
	for {
		res, ok := results.ReadResult(env.ctx)
		if !ok {
			return nil
		}
		if res.IsError() && env.ctx.Err() != nil {
			return nil
		}
		require.False(t, res.IsError(), "search failed: %v", res.Error())
		if items := res.Item(); len(items) > 0 {
			return items[0]
		}
	}
}

func waitChild(t *testing.T, env *e2eEnv, parentID string) *models.Notification {
	t.Helper()
	var child *models.Notification
	require.Eventually(t, func() bool { child = findChildOf(t, env, parentID); return child != nil }, e2eWait, e2eTick,
		"no fallback child for %s", parentID)
	return child
}

// Production shape: the WhatsApp integration's service account lives in the platform
// root partition, the WhatsApp routes in a product partition, and row-level security
// applies. An inbound STOP on the product's receive route still reaches its consumer
// and records the opt-out; START removes it.
func (s *WhatsAppE2ESuite) Test_KeywordsAcrossPartitions() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		env := s.setupWith(t, dep, e2eOptions{restricted: true,
			routeTenant: "d7gi6lkpf2t67dlsqre0", routePartition: "d7gi6lkpf2t67dlsqreg"})
		const seeker = "254733000222"
		// Row-level security is in force (the runtime connects as a non-bypass role): a
		// caller of an unrelated partition cannot see the product's route.
		stranger := &security.AuthenticationClaims{TenantID: "stranger-tenant", PartitionID: "stranger-partition"}
		stranger.Subject = "stranger"
		_, err := env.res.RouteRepo.GetByID(stranger.ClaimsToContext(context.Background()), env.rxRoute)
		require.Error(t, err, "RLS must hide another tenant's route")

		env.postWebhook(t, inboundText(seeker, "wamid.XP-STOP", "STOP"))
		stop := env.waitInbound(t, "wamid.XP-STOP")
		require.Equal(t, env.rxRoute, stop.GetRouteId())
		require.Equal(t, "opt_out", stop.GetPayload().AsMap()[business.PayloadKeyOptOut])
		contactID := stop.GetSource().GetContactId()
		require.NotEmpty(t, contactID)
		optOuts, err := env.res.OptOutRepo.OptedOut(env.ctx, contactID)
		require.NoError(t, err)
		require.True(t, optOuts.Has(contactID, "whatsapp"), "STOP on another partition's route is recorded")

		env.postWebhook(t, inboundText(seeker, "wamid.XP-START", "START"))
		start := env.waitInbound(t, "wamid.XP-START")
		require.Equal(t, "opt_in", start.GetPayload().AsMap()[business.PayloadKeyOptOut])
		optOuts, err = env.res.OptOutRepo.OptedOut(env.ctx, contactID)
		require.NoError(t, err)
		require.False(t, optOuts.Has(contactID, "whatsapp"))
	})
}

// addEmailRoute deploys an email provider in the e2e partition.
func (env *e2eEnv) addEmailRoute(t *testing.T) {
	t.Helper()
	route := &models.Route{Name: "email tx", Mode: models.RouteModeTransmit, RouteType: models.RouteTypeEmailForm,
		Uri: "mem://email-tx-" + strings.ToLower(util.RandomAlphaNumericString(8))}
	route.GenID(env.ctx)
	route.TenantID, route.PartitionID = e2eTenantID, e2ePartitionID
	require.NoError(t, env.res.RouteRepo.Create(repository.SystemScope(env.ctx, "e2e routes"), route))
}

// removeSMSRoutes takes the SMS provider away (the Stawi CV partition has none).
func (env *e2eEnv) removeSMSRoutes(t *testing.T) {
	t.Helper()
	system := repository.SystemScope(env.ctx, "test: no sms provider")
	smsRoutes, err := env.res.RouteRepo.GetByModeTypeAndPartitionID(system, models.RouteModeTransmit, models.RouteTypeSMSForm, e2ePartitionID)
	require.NoError(t, err)
	for _, r := range smsRoutes {
		require.NoError(t, env.res.RouteRepo.Delete(system, r.GetID()))
	}
}

// A WhatsApp send Meta refuses because the template is missing or not approved
// (132001), or because a free-form message fell outside the 24-hour window (131047),
// goes to the recipient's email address when their profile has one, even with an SMS
// provider deployed, and the parent's status says where it went.
func (s *WhatsAppE2ESuite) Test_UndeliverableWhatsAppFallsBackToEmail() {
	tests := []struct {
		name   string
		number string
		code   int
		noSMS  bool
	}{
		{name: "template not approved", number: "254722000031", code: 132001},
		{name: "outside the 24h window", number: "254722000032", code: 131047},
		{name: "outside the 24h window without an SMS provider", number: "254722000033", code: 131047, noSMS: true},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
				env := s.setup(t, dep)
				env.addEmailRoute(t)
				if tt.noSMS {
					env.removeSMSRoutes(t)
				}
				env.graph.mu.Lock()
				env.graph.failCode[tt.number] = tt.code
				env.graph.mu.Unlock()

				wamid := fmt.Sprintf("wamid.IN-EMAIL-%d", tt.code)
				env.postWebhook(t, inboundText(tt.number, wamid, "hi"))
				phoneID := env.waitInbound(t, wamid).GetSource().GetContactId()
				emailID := GiveStubContactEmail(t, phoneID)

				id := env.send(t, &notificationv1.Notification{
					Recipient: &commonv1.ContactLink{ContactId: phoneID}, Type: "whatsapp", Data: "Your pass ends soon",
				})
				var parent *models.NotificationStatus
				require.Eventually(t, func() bool {
					parent = env.status(t, id)
					return parent != nil && parent.Extra.GetString("fallback_sent_on") != ""
				}, e2eWait, e2eTick, "the failure records its fallback: %v", env.status(t, id))
				require.Equal(t, commonv1.STATUS_FAILED, commonv1.STATUS(parent.Status))
				require.Equal(t, models.RouteTypeEmailForm, parent.Extra.GetString("fallback_sent_on"))
				require.Equal(t, fmt.Sprint(tt.code), fmt.Sprint(parent.Extra["error_code"]))

				child := waitChild(t, env, id)
				require.Equal(t, models.RouteTypeEmailForm, child.NotificationType)
				require.Equal(t, emailID, child.RecipientContactID, "the child is addressed to the email contact")
				require.True(t, child.IsFallback())
			})
		})
	}
}

// Without an email address the fallback is SMS, as before.
func (s *WhatsAppE2ESuite) Test_TemplateNotApprovedWithoutEmailFallsBackToSMS() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		env := s.setup(t, dep)
		env.addEmailRoute(t)
		const number = "254722000034"
		env.graph.mu.Lock()
		env.graph.failCode[number] = 132001
		env.graph.mu.Unlock()
		env.postWebhook(t, inboundText(number, "wamid.IN-NOEMAIL", "hi"))
		in := env.waitInbound(t, "wamid.IN-NOEMAIL")

		id := env.send(t, &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ContactId: in.GetSource().GetContactId()}, Type: "whatsapp", Data: "Hello",
		})
		child := waitChild(t, env, id)
		require.Equal(t, models.RouteTypeSMSForm, child.NotificationType)
		require.Equal(t, in.GetSource().GetContactId(), child.RecipientContactID)
	})
}

// A sign-in code stays on the phone (SMS) even when the profile has an email address,
// and an email address that opted out of email is not used: both fall back to SMS.
func (s *WhatsAppE2ESuite) Test_FallbackSkipsEmailForSignInCodesAndOptOuts() {
	tests := []struct {
		name     string
		number   string
		signIn   bool
		optedOut bool
	}{
		{name: "sign-in code", number: "254722000036", signIn: true},
		{name: "email opted out", number: "254722000037", optedOut: true},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
				env := s.setup(t, dep)
				env.addEmailRoute(t)
				env.graph.mu.Lock()
				env.graph.failCode[tt.number] = 132001
				env.graph.mu.Unlock()
				wamid := "wamid.IN-SKIP-" + tt.number
				env.postWebhook(t, inboundText(tt.number, wamid, "hi"))
				phoneID := env.waitInbound(t, wamid).GetSource().GetContactId()
				emailID := GiveStubContactEmail(t, phoneID)
				if tt.optedOut {
					require.NoError(t, env.res.OptOutRepo.OptOut(env.ctx, emailID, models.RouteTypeEmailForm, "stop", "test"))
				}

				n := &notificationv1.Notification{
					Recipient: &commonv1.ContactLink{ContactId: phoneID}, Type: "whatsapp", Data: "Hello",
				}
				if tt.signIn {
					tdata, err := structpb.NewStruct(map[string]any{"text": "Your code is {{.code}}"})
					require.NoError(t, err)
					_, err = env.res.NotificationBusiness.TemplateSave(env.ctx, &notificationv1.TemplateSaveRequest{
						Name: "template.profilev1.contact.verification", LanguageCode: "en", Data: tdata})
					require.NoError(t, err)
					payload, err := structpb.NewStruct(map[string]any{"code": "482913"})
					require.NoError(t, err)
					n = &notificationv1.Notification{
						Recipient: &commonv1.ContactLink{ContactId: phoneID}, Type: "whatsapp",
						Template: "template.profilev1.contact.verification", Payload: payload,
					}
				}
				id := env.send(t, n)
				child := waitChild(t, env, id)
				require.Equal(t, models.RouteTypeSMSForm, child.NotificationType)
				require.Equal(t, phoneID, child.RecipientContactID)
			})
		})
	}
}

// When the fallback fails too, the parent's status says no channel delivered it.
func (s *WhatsAppE2ESuite) Test_FailedFallbackMarksParentUndeliverable() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		env := s.setup(t, dep)
		env.addEmailRoute(t)
		const number = "254722000035"
		env.graph.mu.Lock()
		env.graph.failCode[number] = 131047
		env.graph.mu.Unlock()
		env.postWebhook(t, inboundText(number, "wamid.IN-FBFAIL", "hi"))
		phoneID := env.waitInbound(t, "wamid.IN-FBFAIL").GetSource().GetContactId()
		GiveStubContactEmail(t, phoneID)

		id := env.send(t, &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ContactId: phoneID}, Type: "whatsapp", Data: "Hello",
		})
		child := waitChild(t, env, id)
		env.waitStatus(t, child.GetID(), commonv1.STATUS_IN_PROCESS)

		_, err := env.notifCli.StatusUpdate(env.ctx, &commonv1.StatusUpdateRequest{
			Id: child.GetID(), State: commonv1.STATE_INACTIVE, Status: commonv1.STATUS_FAILED,
		})
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			st := env.status(t, id)
			return st != nil && st.Extra.GetString(events.StatusExtraFallbackFailed) == models.RouteTypeEmailForm &&
				st.Extra.GetString(events.StatusExtraDeliveryError) == events.DeliveryErrorUnreachable
		}, e2eWait, e2eTick, "the parent says every channel failed: %v", env.status(t, id))
	})
}

// With no SMS provider (no SMS route), a number that is not on WhatsApp cannot be
// reached at all: the send fails once, finally, with delivery_error
// recipient_unreachable, and no fallback is created or retried. A sign-in flow reading
// the status can tell the person to use an email address or a WhatsApp number.
func (s *WhatsAppE2ESuite) Test_NotOnWhatsAppWithoutSMSFailsClearly() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		env := s.setup(t, dep)
		system := repository.SystemScope(env.ctx, "test: no sms provider")
		smsRoutes, err := env.res.RouteRepo.GetByModeTypeAndPartitionID(system, models.RouteModeTransmit, models.RouteTypeSMSForm, e2ePartitionID)
		require.NoError(t, err)
		for _, r := range smsRoutes {
			if r.RouteType == models.RouteTypeSMSForm {
				require.NoError(t, env.res.RouteRepo.Delete(system, r.GetID()))
			}
		}

		const number = "254722000009"
		env.graph.mu.Lock()
		env.graph.notOnWhatsApp[number] = true
		env.graph.mu.Unlock()
		env.postWebhook(t, inboundText(number, "wamid.IN-NOSMS", "hi"))
		in := env.waitInbound(t, "wamid.IN-NOSMS")

		id := env.send(t, &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ContactId: in.GetSource().GetContactId()}, Type: "whatsapp", Data: "Your code is 1234",
		})
		require.Eventually(t, func() bool {
			st := env.status(t, id)
			return st != nil && commonv1.STATUS(st.Status) == commonv1.STATUS_FAILED &&
				st.Extra.GetString(events.StatusExtraDeliveryError) == events.DeliveryErrorUnreachable
		}, e2eWait, e2eTick, "the failure names why: %v", env.status(t, id))
		require.Never(t, func() bool { return findChildOf(t, env, id) != nil }, time.Second, e2eTick,
			"no fallback without a route to carry it")
	})
}

// A sign-in code to a phone contact goes out as the Meta authentication template
// stawi_login_code (seeded on the contact verification template), in English even for
// a Swahili-speaking person since only the en template is approved, with the code in the body and in the copy-code button, so it is delivered
// outside the 24-hour window without any SMS provider.
func (s *WhatsAppE2ESuite) Test_SignInCodeUsesAuthenticationTemplate() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		env := s.setup(t, dep)
		const number = "254722000077"
		env.postWebhook(t, inboundText(number, "wamid.IN-OTP", "hi"))
		in := env.waitInbound(t, "wamid.IN-OTP")

		// The contact verification template as the 20261203 and 20261204 data migrations
		// leave it (this package's database is built from the models, without the SQL seeds).
		data, err := structpb.NewStruct(map[string]any{"text": "Your code is {{.code}}"})
		require.NoError(t, err)
		extra, err := structpb.NewStruct(map[string]any{"whatsapp": map[string]any{
			"name": "stawi_login_code", "language": "en", "languages": map[string]any{"en": "en"},
			"params": []any{"code"}, "button_params": []any{"code"}}})
		require.NoError(t, err)
		_, err = env.res.NotificationBusiness.TemplateSave(env.ctx, &notificationv1.TemplateSaveRequest{
			Name: "template.profilev1.contact.verification", LanguageCode: "sw", Data: data, Extra: extra})
		require.NoError(t, err)

		payload, err := structpb.NewStruct(map[string]any{"code": "482913", "expiryDate": "10:15"})
		require.NoError(t, err)
		before := env.graph.count()
		n := &notificationv1.Notification{
			Recipient: &commonv1.ContactLink{ContactId: in.GetSource().GetContactId()}, Type: "whatsapp",
			Template: "template.profilev1.contact.verification", Payload: payload,
		}
		n.AutoRelease = true
		n.Language = "sw"
		stream, err := env.notifCli.Send(env.ctx, &notificationv1.SendRequest{Data: []*notificationv1.Notification{n}})
		require.NoError(t, err)
		_, err = stream.Receive()
		require.NoError(t, err)
		_ = stream.Close()

		sent := env.waitGraph(t, before+1)
		require.Equal(t, "template", sent["type"])
		tmpl := sent["template"].(map[string]any)
		require.Equal(t, "stawi_login_code", tmpl["name"])
		require.Equal(t, "en", tmpl["language"].(map[string]any)["code"], "Meta only approved the en template")
		components := tmpl["components"].([]any)
		require.Len(t, components, 2)
		body, button := components[0].(map[string]any), components[1].(map[string]any)
		require.Equal(t, "482913", body["parameters"].([]any)[0].(map[string]any)["text"])
		require.Equal(t, "button", button["type"])
		require.Equal(t, "482913", button["parameters"].([]any)[0].(map[string]any)["text"])
	})
}
