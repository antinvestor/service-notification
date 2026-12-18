// Package config configures the Stawi chat notification integration.
package config

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/config"
)

const (
	memScheme = "mem://"
	// MinEventIDSecretBytes is the shortest CHAT_EVENT_ID_SECRET accepted, after trimming.
	MinEventIDSecretBytes = 32
)

// ChatConfig configures the chat integration: outbound notifications on one chat route
// are posted into the person's private bot room, and the person's replies in that room
// return as inbound notifications on one receive route.
type ChatConfig struct {
	config.ConfigurationDefault

	ChatServiceURI                           string        `envDefault:"" env:"CHAT_SERVICE_URI"`
	ChatServiceWorkloadAPITargetPath         string        `envDefault:"/ns/chat/sa/service-chat" env:"CHAT_SERVICE_WORKLOAD_API_TARGET_PATH"`
	ChatHTTPTimeout                          time.Duration `envDefault:"10s" env:"CHAT_HTTP_TIMEOUT"`
	NotificationServiceURI                   string        `envDefault:"" env:"NOTIFICATION_SERVICE_URI"`
	NotificationServiceWorkloadAPITargetPath string        `envDefault:"/ns/notifications/sa/service-notification" env:"NOTIFICATION_SERVICE_WORKLOAD_API_TARGET_PATH"`

	// TxRouteID is the send route this deployment serves; TxQueueURI is that route's queue.
	TxRouteID        string `envDefault:"" env:"TX_ROUTE_ID"`
	TxQueueName      string `envDefault:"notifications.chat.dequeue" env:"TX_QUEUE_NAME"`
	TxQueueURI       string `envDefault:"" env:"TX_QUEUE_URI"`
	RxRouteID        string `envDefault:"" env:"RX_ROUTE_ID"`
	InboundQueueName string `envDefault:"notifications.chat.inbound" env:"INBOUND_QUEUE_NAME"`
	// InboundQueueURI is the subject chat publishes bot-room messages to.
	InboundQueueURI string `envDefault:"" env:"INBOUND_QUEUE_URI"`

	// EventIDSecret keys the chat event ids of replies (HMAC). It must be the same on
	// every replica and is never logged.
	EventIDSecret string `envDefault:"" env:"CHAT_EVENT_ID_SECRET" json:"-"`

	// BotRoomName names the private room opened with each person.
	BotRoomName string `envDefault:"Overdo" env:"BOT_ROOM_NAME"`
	// RoomCacheSize bounds the profile -> room id cache.
	RoomCacheSize int `envDefault:"100000" env:"ROOM_CACHE_SIZE"`
}

// Normalise trims the surrounding whitespace of the route ids, URIs, queue and room names,
// once, where the config is loaded (a stray newline in an env value must not change what
// is compared or dialled). The event id secret is never changed: Validate refuses one
// with surrounding whitespace instead.
func (c *ChatConfig) Normalise() {
	for _, v := range []*string{
		&c.ChatServiceURI, &c.NotificationServiceURI, &c.TxRouteID, &c.RxRouteID,
		&c.TxQueueName, &c.TxQueueURI, &c.InboundQueueName, &c.InboundQueueURI, &c.BotRoomName,
	} {
		*v = strings.TrimSpace(*v)
	}
}

// Validate reports every missing or unsafe setting.
func (c *ChatConfig) Validate() error {
	var errs []error
	required := []struct{ env, value string }{
		{"CHAT_SERVICE_URI", c.ChatServiceURI},
		{"NOTIFICATION_SERVICE_URI", c.NotificationServiceURI},
		{"TX_ROUTE_ID", c.TxRouteID},
		{"TX_QUEUE_URI", c.TxQueueURI},
		{"RX_ROUTE_ID", c.RxRouteID},
		{"INBOUND_QUEUE_URI", c.InboundQueueURI},
		{"BOT_ROOM_NAME", c.BotRoomName},
	}
	for _, r := range required {
		if strings.TrimSpace(r.value) == "" {
			errs = append(errs, fmt.Errorf("%s is required", r.env))
		}
	}
	if len(c.EventIDSecret) < MinEventIDSecretBytes {
		errs = append(errs, fmt.Errorf("CHAT_EVENT_ID_SECRET is required and must be at least %d bytes", MinEventIDSecretBytes))
	}
	if c.EventIDSecret != strings.TrimSpace(c.EventIDSecret) {
		errs = append(errs, errors.New("CHAT_EVENT_ID_SECRET must not start or end with whitespace"))
	}
	if c.RoomCacheSize <= 0 {
		errs = append(errs, errors.New("ROOM_CACHE_SIZE must be positive"))
	}

	if c.durableEnvironment() {
		for _, q := range []struct{ env, uri string }{{"TX_QUEUE_URI", c.TxQueueURI}, {"INBOUND_QUEUE_URI", c.InboundQueueURI}} {
			if strings.HasPrefix(q.uri, memScheme) {
				errs = append(errs, fmt.Errorf("%s must not be an in-memory queue in %s", q.env, c.ServiceEnvironment))
			}
		}
	}
	return errors.Join(errs...)
}

func (c *ChatConfig) durableEnvironment() bool {
	switch strings.ToLower(c.ServiceEnvironment) {
	case "staging", "prod", "production":
		return true
	default:
		return false
	}
}
