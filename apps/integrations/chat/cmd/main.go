package main

import (
	"context"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"buf.build/gen/go/stawi/chat/connectrpc/go/v2/chat/v1/chatv1connect"
	apis "github.com/antinvestor/common/v3"
	"github.com/antinvestor/common/v3/connection"
	"github.com/antinvestor/common/v3/connection/options"
	"github.com/antinvestor/common/v3/servicecatalog"
	aconfig "github.com/antinvestor/service-notification/apps/integrations/chat/config"
	"github.com/antinvestor/service-notification/apps/integrations/chat/service"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/util"
)

func main() {
	ctx := context.Background()

	cfg, err := config.LoadWithOIDC[aconfig.ChatConfig](ctx)
	if err != nil {
		util.Log(ctx).WithError(err).Fatal("could not process configs")
		return
	}
	if err = cfg.Validate(); err != nil {
		util.Log(ctx).WithError(err).Fatal("invalid chat integration configuration")
		return
	}

	if cfg.Name() == "" {
		cfg.ServiceName = "integration_notification_chat"
	}

	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithConfig(&cfg))
	defer svc.Stop(ctx)

	logger := svc.Log(ctx)

	chatCli, err := setupChatClient(ctx, cfg)
	if err != nil {
		logger.WithError(err).Fatal("could not setup chat client")
	}

	notificationCli, err := setupNotificationClient(ctx, cfg)
	if err != nil {
		logger.WithError(err).Fatal("could not setup notification client")
	}

	rooms := service.NewRoomResolver(chatCli, cfg.BotRoomName, cfg.RoomCacheSize)
	outbound := service.NewOutbound(rooms, chatCli, notificationCli, []byte(strings.TrimSpace(cfg.EventIDSecret)), cfg.TxRouteID)
	inbound := service.NewInbound(notificationCli, cfg.RxRouteID)

	svc.Init(ctx,
		frame.WithRegisterSubscriber(cfg.TxQueueName, cfg.TxQueueURI, outbound),
		frame.WithRegisterSubscriber(cfg.InboundQueueName, cfg.InboundQueueURI, inbound),
	)

	logger.Info("Initiating chat integration server operations")
	if err = svc.Run(ctx, ""); err != nil {
		logger.WithError(err).Error("could not run Server")
	}
}

// httpTimeout sets the timeout of the HTTP client a service client is built on, at
// construction, so no call carries its own deadline.
type httpTimeout time.Duration

func (h httpTimeout) Apply(o *apis.DialSettings) {
	o.HTTPDialOpts = append(o.HTTPDialOpts, options.WithHTTPTimeout(time.Duration(h)))
}

func setupChatClient(ctx context.Context, cfg aconfig.ChatConfig) (chatv1connect.ChatServiceClient, error) {
	return connection.NewServiceClient(ctx, &cfg, apis.ServiceTarget{
		Endpoint:              cfg.ChatServiceURI,
		WorkloadAPITargetPath: cfg.ChatServiceWorkloadAPITargetPath,
		ServiceID:             servicecatalog.ServiceChatDrone,
	}, chatv1connect.NewChatServiceClient, httpTimeout(cfg.ChatHTTPTimeout))
}

func setupNotificationClient(ctx context.Context, cfg aconfig.ChatConfig) (notificationv1connect.NotificationServiceClient, error) {
	return connection.NewServiceClient(ctx, &cfg, apis.ServiceTarget{
		Endpoint:              cfg.NotificationServiceURI,
		WorkloadAPITargetPath: cfg.NotificationServiceWorkloadAPITargetPath,
		ServiceID:             servicecatalog.ServiceNotification,
	}, notificationv1connect.NewNotificationServiceClient, httpTimeout(cfg.ChatHTTPTimeout))
}
