package config_test

import (
	"testing"

	"github.com/antinvestor/service-notification/apps/integrations/chat/config"
	"github.com/stretchr/testify/require"
)

func validConfig() config.ChatConfig {
	cfg := config.ChatConfig{
		ChatServiceURI:         "chat.stawi:80",
		NotificationServiceURI: "notification:80",
		TxRouteID:              "overdo-chat",
		TxQueueURI:             "nats://nats/tx",
		RxRouteID:              "overdo-in",
		InboundQueueURI:        "nats://nats/in",
		BotRoomName:            "Overdo",
		RoomCacheSize:          100000,
		EventIDSecret:          "0123456789abcdef0123456789abcdef",
	}
	return cfg
}

func TestConfigValidation(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		mutate  func(*config.ChatConfig)
		wantErr string
	}{
		{name: "valid", mutate: func(*config.ChatConfig) {}},
		{name: "mem allowed in dev", mutate: func(c *config.ChatConfig) {
			c.ServiceEnvironment = "development"
			c.TxQueueURI, c.InboundQueueURI = "mem://tx", "mem://in"
		}},
		{name: "missing chat uri", mutate: func(c *config.ChatConfig) { c.ChatServiceURI = "" }, wantErr: "CHAT_SERVICE_URI"},
		{name: "missing notification uri", mutate: func(c *config.ChatConfig) { c.NotificationServiceURI = "" }, wantErr: "NOTIFICATION_SERVICE_URI"},
		{name: "missing tx route", mutate: func(c *config.ChatConfig) { c.TxRouteID = "" }, wantErr: "TX_ROUTE_ID"},
		{name: "missing tx queue", mutate: func(c *config.ChatConfig) { c.TxQueueURI = "" }, wantErr: "TX_QUEUE_URI"},
		{name: "missing rx route", mutate: func(c *config.ChatConfig) { c.RxRouteID = "" }, wantErr: "RX_ROUTE_ID"},
		{name: "missing inbound queue", mutate: func(c *config.ChatConfig) { c.InboundQueueURI = "" }, wantErr: "INBOUND_QUEUE_URI"},
		{name: "missing room name", mutate: func(c *config.ChatConfig) { c.BotRoomName = "" }, wantErr: "BOT_ROOM_NAME"},
		{name: "missing event id secret", mutate: func(c *config.ChatConfig) { c.EventIDSecret = "" }, wantErr: "CHAT_EVENT_ID_SECRET"},
		{name: "short event id secret", mutate: func(c *config.ChatConfig) { c.EventIDSecret = "too-short-secret" }, wantErr: "CHAT_EVENT_ID_SECRET"},
		{name: "padded short event id secret", mutate: func(c *config.ChatConfig) { c.EventIDSecret = "  0123456789abcdef  \n" }, wantErr: "CHAT_EVENT_ID_SECRET"},
		{name: "secret with a trailing newline is refused, not trimmed", mutate: func(c *config.ChatConfig) {
			c.EventIDSecret = "0123456789abcdef0123456789abcdef\n"
		}, wantErr: "whitespace"},
		{name: "secret with a leading space is refused", mutate: func(c *config.ChatConfig) {
			c.EventIDSecret = " 0123456789abcdef0123456789abcdef"
		}, wantErr: "whitespace"},
		{name: "bad cache size", mutate: func(c *config.ChatConfig) { c.RoomCacheSize = 0 }, wantErr: "ROOM_CACHE_SIZE"},
		{name: "mem tx queue in production", mutate: func(c *config.ChatConfig) {
			c.ServiceEnvironment = "production"
			c.TxQueueURI = "mem://tx"
		}, wantErr: "TX_QUEUE_URI"},
		{name: "mem inbound queue in staging", mutate: func(c *config.ChatConfig) {
			c.ServiceEnvironment = "staging"
			c.InboundQueueURI = "mem://in"
		}, wantErr: "INBOUND_QUEUE_URI"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := validConfig()
			tc.mutate(&cfg)
			err := cfg.Validate()
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestConfigErrorNeverEchoesTheSecret(t *testing.T) {
	t.Parallel()
	cfg := validConfig()
	cfg.EventIDSecret = "short-but-secret"
	err := cfg.Validate()
	require.Error(t, err)
	require.NotContains(t, err.Error(), "short-but-secret")
}

func TestNormalizeTrimsIdsAndURIsButNotTheSecret(t *testing.T) {
	t.Parallel()
	cfg := validConfig()
	cfg.TxRouteID = "overdo-chat\n"
	cfg.RxRouteID = " overdo-in "
	cfg.ChatServiceURI = "chat.stawi:80\n"
	cfg.NotificationServiceURI = "\tnotification:80"
	cfg.EventIDSecret = "0123456789abcdef0123456789abcdef"
	cfg.Normalise()

	require.Equal(t, "overdo-chat", cfg.TxRouteID)
	require.Equal(t, "overdo-in", cfg.RxRouteID)
	require.Equal(t, "chat.stawi:80", cfg.ChatServiceURI)
	require.Equal(t, "notification:80", cfg.NotificationServiceURI)
	require.Equal(t, "0123456789abcdef0123456789abcdef", cfg.EventIDSecret)
	require.NoError(t, cfg.Validate())

	cfg.EventIDSecret = "0123456789abcdef0123456789abcdef\n"
	cfg.Normalise()
	require.Equal(t, "0123456789abcdef0123456789abcdef\n", cfg.EventIDSecret, "the secret is never changed silently")
	require.Error(t, cfg.Validate())
}
