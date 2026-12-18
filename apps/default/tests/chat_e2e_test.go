package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	chatv1 "buf.build/gen/go/stawi/chat/protocolbuffers/go/chat/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/service-notification/apps/default/service/handlers"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	chatservice "github.com/antinvestor/service-notification/apps/integrations/chat/service"
	"github.com/antinvestor/service-notification/pkg/constants"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// ChatE2ESuite runs the chat route type through the real core: Send (QueueOut) to a tx
// route and the chat integration's inbound worker to Receive (QueueIn) on an rx route.
type ChatE2ESuite struct {
	BaseTestSuite
}

func TestChatE2ESuite(t *testing.T) {
	suite.Run(t, new(ChatE2ESuite))
}

type routeSink struct {
	mu       sync.Mutex
	headers  []map[string]string
	payloads [][]byte
}

func (r *routeSink) Handle(_ context.Context, headers map[string]string, payload []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.headers = append(r.headers, headers)
	r.payloads = append(r.payloads, payload)
	return nil
}

func (r *routeSink) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.payloads)
}

func (s *ChatE2ESuite) Test_ChatSendAndReceive() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res := s.CreateService(t, dep)

		claims := &security.AuthenticationClaims{TenantID: e2eTenantID, PartitionID: e2ePartitionID,
			ServiceName: "service_notification_chat", Roles: []string{security.ConstantSystemInternalRole}}
		claims.Subject = "integration-chat"
		ctx = claims.ClaimsToContext(ctx)

		pool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
		qMan := svc.QueueManager()
		suffix := util.RandomAlphaNumericString(8)
		addRoute := func(name, mode string, ephemeral bool) (*models.Route, *routeSink) {
			topic := "mem://chat-" + name + "-" + suffix
			route := &models.Route{Name: name, Mode: mode, RouteType: "chat", Uri: topic}
			route.GenID(ctx)
			route.TenantID, route.PartitionID = e2eTenantID, e2ePartitionID
			require.NoError(t, res.RouteRepo.Create(repository.SystemScope(ctx, "e2e routes"), route))
			if ephemeral { // the model cannot write the column (see models.Route.Ephemeral)
				require.NoError(t, pool.DB(ctx, false).Exec("UPDATE routes SET ephemeral = true WHERE id = ?", route.ID).Error)
			}
			sink := &routeSink{}
			require.NoError(t, qMan.AddPublisher(ctx, "owner-"+route.ID, topic))
			require.NoError(t, qMan.AddSubscriber(ctx, "sink-"+route.ID, topic, sink))
			return route, sink
		}
		txRoute, txSink := addRoute("overdo-chat", models.RouteModeTransmit, true)
		rxRoute, rxSink := addRoute("overdo-in", models.RouteModeReceive, true)

		coreMux := http.NewServeMux()
		server := connect.NewServer()
		notificationv1connect.RegisterNotificationServiceHandler(server, handlers.NewNotificationServer(svc.WorkManager(), res.NotificationBusiness))
		connecthttp.Mount(coreMux, server)
		coreSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			coreMux.ServeHTTP(w, r.WithContext(claims.ClaimsToContext(r.Context())))
		}))
		t.Cleanup(coreSrv.Close)
		notifCli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(coreSrv.Client(), coreSrv.URL)))

		parentID := xid.New().String() // the person's message this reply answers
		t.Run("send to a chat route reaches it for a profile with no contacts", func(t *testing.T) {
			stream, err := notifCli.Send(ctx, &notificationv1.SendRequest{Data: []*notificationv1.Notification{{
				Id:          xid.New().String(),
				AutoRelease: true,
				Language:    "en",
				RouteId:     txRoute.GetID(),
				Recipient:   &commonv1.ContactLink{ProfileId: "p-nocontacts"},
				ParentId:    parentID,
				Data:        "plan your day",
			}}})
			require.NoError(t, err)
			_, err = stream.Receive()
			require.NoError(t, err)
			_ = stream.Close()

			require.Eventually(t, func() bool { return txSink.count() == 1 }, 20*time.Second, 100*time.Millisecond)
			txSink.mu.Lock()
			defer txSink.mu.Unlock()
			require.Equal(t, txRoute.GetID(), txSink.headers[0][constants.RouteIDHeaderName])
			var got notificationv1.Notification
			require.NoError(t, proto.Unmarshal(txSink.payloads[0], &got))
			require.Equal(t, "p-nocontacts", got.GetRecipient().GetProfileId())
			require.Equal(t, "plan your day", got.GetData())
			require.Equal(t, parentID, got.GetParentId(), "the parent reaches the integration")
			eventID, err := chatservice.EventIDFor([]byte("e2e-secret-e2e-secret-e2e-secret-e2e"), got.GetId(), got.GetParentId())
			require.NoError(t, err)
			require.Greater(t, eventID, parentID, "the chat event id the integration derives from the published payload sorts after the parent")
		})

		t.Run("a chat message is received on the rx route and is not purged", func(t *testing.T) {
			eventID := xid.New().String() // chat's own event id, minted when the person wrote
			payload, err := protojson.Marshal(&chatv1.Payload{
				Type: chatv1.PayloadType_PAYLOAD_TYPE_TEXT,
				Data: &chatv1.Payload_Text{Text: &chatv1.TextContent{Body: "done with the report"}},
			})
			require.NoError(t, err)
			fact, err := json.Marshal(map[string]any{
				"event_id": eventID, "room_id": "room-1", "profile_id": "p-nocontacts",
				"room_event_type": "ROOM_EVENT_TYPE_MESSAGE", "payload_type": "PAYLOAD_TYPE_TEXT",
				"payload": json.RawMessage(payload),
			})
			require.NoError(t, err)

			inbound := chatservice.NewInbound(notifCli, rxRoute.GetID())
			require.NoError(t, inbound.Handle(ctx, nil, fact))
			require.NoError(t, inbound.Handle(ctx, nil, fact), "a redelivery is the same message")

			require.Eventually(t, func() bool { return rxSink.count() >= 1 }, 20*time.Second, 100*time.Millisecond)
			time.Sleep(2 * time.Second) // a duplicate publish would have arrived by now
			require.Equal(t, 1, rxSink.count(), "the redelivery is the same message: published once")
			rxSink.mu.Lock()
			var got notificationv1.Notification
			require.NoError(t, proto.Unmarshal(rxSink.payloads[0], &got))
			require.Equal(t, rxRoute.GetID(), rxSink.headers[0][constants.RouteIDHeaderName])
			rxSink.mu.Unlock()
			require.Equal(t, "p-nocontacts", got.GetSource().GetProfileId())
			require.Equal(t, "done with the report", got.GetData())

			// Retention goes by the time the database stored the row.
			var received time.Time
			require.NoError(t, pool.DB(ctx, true).Raw("SELECT received_at FROM notifications WHERE id = ?", got.GetId()).Scan(&received).Error)
			require.WithinDuration(t, time.Now(), received, time.Minute)

			_, err = repository.NewRetentionRepository(pool).PurgeEphemeral(ctx, time.Now().Add(-30*24*time.Hour), 5000)
			require.NoError(t, err)
			_, err = res.NotificationRepo.GetByID(repository.SystemScope(ctx, "e2e"), got.GetId())
			require.NoError(t, err, "a fresh message survives the purge")
		})
	})
}

// A new pod serves traffic before the migration job has run (they roll together): with
// the columns this release adds absent, saving, sending and receiving a notification and
// creating a route must still work.
func (s *ChatE2ESuite) Test_OldSchemaStillSaves() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, res := s.CreateService(t, dep)
		pool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
		db := pool.DB(ctx, false)
		require.NoError(t, db.Exec("ALTER TABLE notifications DROP COLUMN received_at").Error)
		require.NoError(t, db.Exec("ALTER TABLE routes DROP COLUMN ephemeral").Error)

		route := &models.Route{Name: "old-schema", Mode: models.RouteModeTransmit, RouteType: "chat", Uri: "mem://old-schema"}
		route.GenID(ctx)
		route.TenantID, route.PartitionID = e2eTenantID, e2ePartitionID
		require.NoError(t, res.RouteRepo.Create(repository.SystemScope(ctx, "old schema"), route))

		out, err := res.NotificationBusiness.QueueOut(ctx, &notificationv1.Notification{
			Id: xid.New().String(), Language: "en", Recipient: &commonv1.ContactLink{ContactId: "epochTesting"}, Data: "hello"})
		require.NoError(t, err)
		in, err := res.NotificationBusiness.QueueIn(ctx, &notificationv1.Notification{
			Id: xid.New().String(), Language: "en", Recipient: &commonv1.ContactLink{ContactId: "epochTesting"}, Data: "hi"})
		require.NoError(t, err)

		for _, id := range []string{out.GetId(), in.GetId()} {
			require.Eventually(t, func() bool {
				n, getErr := res.NotificationRepo.GetByID(repository.SystemScope(ctx, "old schema"), id)
				return getErr == nil && n != nil
			}, 20*time.Second, 200*time.Millisecond, "saved and read back without the new columns")
		}
	})
}
