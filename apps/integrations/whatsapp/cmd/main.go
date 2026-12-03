package main

import (
	"context"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	"buf.build/gen/go/antinvestor/settingz/connectrpc/go/v2/settings/v1/settingsv1connect"
	apis "github.com/antinvestor/common/v3"
	"github.com/antinvestor/common/v3/connection"
	"github.com/antinvestor/common/v3/servicecatalog"
	aconfig "github.com/antinvestor/service-notification/apps/integrations/whatsapp/config"
	"github.com/antinvestor/service-notification/apps/integrations/whatsapp/service/client"
	"github.com/antinvestor/service-notification/apps/integrations/whatsapp/service/handlers"
	"github.com/antinvestor/service-notification/apps/integrations/whatsapp/service/queue"
	"github.com/antinvestor/service-notification/pkg/events"
	"github.com/antinvestor/service-notification/pkg/utility"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/util"
)

func main() {
	ctx := context.Background()

	cfg, err := config.LoadWithOIDC[aconfig.WhatsAppConfig](ctx)
	if err != nil {
		util.Log(ctx).WithError(err).Error("could not process configs")
		return
	}

	if cfg.Name() == "" {
		cfg.ServiceName = "integration_notification_whatsapp"
	}

	ctx, svc := frame.NewServiceWithContext(ctx, frame.WithConfig(&cfg))
	defer svc.Stop(ctx)

	logger := svc.Log(ctx)
	eventsMan := svc.EventsManager()

	notificationCli, err := setupNotificationClient(ctx, cfg)
	if err != nil {
		logger.WithError(err).Fatal("could not setup notification client")
	}

	profileCli, err := setupProfileClient(ctx, cfg)
	if err != nil {
		logger.WithError(err).Fatal("could not setup profile client")
	}

	settingsCli, err := setupSettingsClient(ctx, cfg)
	if err != nil {
		logger.WithError(err).Fatal("could not setup settings client")
	}

	whatsAppCli := client.NewClient(&cfg, profileCli, settingsCli)

	// Phone number ids are not secret: logged so an operator can check the deployed
	// numbers (e.g. that the secret's default number is the expected one). Secrets are
	// reported only as present or absent.
	logger.WithFields(map[string]any{
		"default_phone_number_id": cfg.PhoneNumberID,
		"send_routes":             cfg.SendRoutes,
		"receive_routes":          cfg.ReceiveRoutes,
		"access_token_set":        cfg.AccessToken != "",
		"app_secret_set":          cfg.AppSecret != "",
		"verify_token_set":        cfg.VerifyToken != "",
	}).Info("WhatsApp numbers configured")

	senders := utility.NewSenderResolver(profileCli, time.Duration(cfg.SenderCacheTTLSeconds)*time.Second).
		WithCreateLimit(cfg.SenderCreateLimitPerMinute)
	webhook := handlers.NewWebhookServer(&cfg, notificationCli, whatsAppCli, senders)
	messageHandler := queue.NewMessageToSend(eventsMan, whatsAppCli)

	serviceOptions := []frame.Option{
		frame.WithHTTPHandler(webhook.NewRouterV1()),
		frame.WithRegisterEvents(events.NewNotificationStatusUpdate(ctx, notificationCli)),
		frame.WithRegisterSubscriber(cfg.QueueWhatsAppDequeueName, cfg.QueueWhatsAppDequeueURI, messageHandler),
	}

	svc.Init(ctx, serviceOptions...)

	logger.Info("Initiating WhatsApp integration server operations")
	if err = svc.Run(ctx, ""); err != nil {
		logger.WithError(err).Error("could not run Server")
	}
}

func setupProfileClient(ctx context.Context, cfg aconfig.WhatsAppConfig) (profilev1connect.ProfileServiceClient, error) {
	return connection.NewServiceClient(ctx, &cfg, apis.ServiceTarget{
		Endpoint:              cfg.ProfileServiceURI,
		WorkloadAPITargetPath: cfg.ProfileServiceWorkloadAPITargetPath,
		ServiceID:             servicecatalog.ServiceProfile,
	}, profilev1connect.NewProfileServiceClient)
}

func setupNotificationClient(ctx context.Context, cfg aconfig.WhatsAppConfig) (notificationv1connect.NotificationServiceClient, error) {
	return connection.NewServiceClient(ctx, &cfg, apis.ServiceTarget{
		Endpoint:              cfg.NotificationServiceURI,
		WorkloadAPITargetPath: cfg.NotificationServiceWorkloadAPITargetPath,
		ServiceID:             servicecatalog.ServiceNotification,
	}, notificationv1connect.NewNotificationServiceClient)
}

func setupSettingsClient(ctx context.Context, cfg aconfig.WhatsAppConfig) (settingsv1connect.SettingsServiceClient, error) {
	return connection.NewServiceClient(ctx, &cfg, apis.ServiceTarget{
		Endpoint:              cfg.SettingsServiceURI,
		WorkloadAPITargetPath: cfg.SettingsServiceWorkloadAPITargetPath,
		ServiceID:             servicecatalog.ServiceSettings,
	}, settingsv1connect.NewSettingsServiceClient)
}
