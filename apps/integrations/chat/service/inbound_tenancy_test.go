package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/common/v3/interceptors"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"
)

// headerNotification records the X-Tenant-Id and X-Partition-Id each Receive call carries.
type headerNotification struct {
	notificationv1connect.UnimplementedNotificationServiceHandler

	mu      sync.Mutex
	headers [][2]string
}

func (h *headerNotification) Receive(
	ctx context.Context, _ *notificationv1.ReceiveRequest, stream notificationv1connect.NotificationServiceReceiveServerStream,
) error {
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		h.mu.Lock()
		h.headers = append(h.headers, [2]string{
			info.RequestHeader().Get("X-Tenant-Id"), info.RequestHeader().Get("X-Partition-Id"),
		})
		h.mu.Unlock()
	}
	return stream.Send(&notificationv1.ReceiveResponse{})
}

func (h *headerNotification) calls() [][2]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([][2]string(nil), h.headers...)
}

// client is built with the same partition interceptor the real service clients carry
// (common connection.NewServiceClient), so tenancy headers are what production sends.
func (h *headerNotification) client(t *testing.T) notificationv1connect.NotificationServiceClient {
	t.Helper()
	mux := http.NewServeMux()
	server := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(server, h)
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return notificationv1connect.NewNotificationServiceClient(connect.NewClient(
		connecthttp.NewTransport(srv.Client(), srv.URL),
		interceptors.NewPartitionInfoInterceptor("test"),
	))
}

// A bot-room fact published under the room's tenancy (chat sets tenant and partition
// claims; Frame copies them into the message headers) reaches Receive with the same
// X-Tenant-Id and X-Partition-Id, so the notification service handles it in the app's
// tenancy rather than the integration's own. The message goes through a real Frame queue.
func TestInboundFactReceivesInTheRoomsTenancy(t *testing.T) {
	notif := &headerNotification{}
	in := NewInbound(notif.client(t), rxRoute)

	queueURI := "mem://chat-inbound-tenancy"
	cfg, err := config.FromEnv[config.ConfigurationDefault]()
	require.NoError(t, err)
	cfg.ServerPort = ""
	ctx, svc := frame.NewServiceWithContext(t.Context(),
		frame.WithConfig(&cfg),
		frametests.WithNoopDriver(),
		frame.WithRegisterPublisher("in", queueURI),
		frame.WithRegisterSubscriber("in", queueURI, in),
	)
	t.Cleanup(func() { svc.Stop(ctx) })
	require.NoError(t, svc.Run(ctx, ""))

	claims := &security.AuthenticationClaims{TenantID: "tenant-app", PartitionID: "partition-app"}
	pubCtx := claims.ClaimsToContext(ctx)
	require.NoError(t, svc.QueueManager().Publish(pubCtx, "in",
		json.RawMessage(factJSON(t, ev1, "p1", textPayload("done with the report")))))

	require.Eventually(t, func() bool { return len(notif.calls()) == 1 }, 20*time.Second, 50*time.Millisecond)
	header := notif.calls()[0]
	require.Equal(t, [2]string{"tenant-app", "partition-app"}, header)
}
