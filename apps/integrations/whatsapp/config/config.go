package config

import (
	"strings"

	"github.com/pitabwire/frame/v3/config"
)

// WhatsAppConfig configures the WhatsApp Business Cloud API integration.
//
// Per-connection credentials (access token, phone number id, app secret, verify token)
// live in the settings service keyed by connection or route id; the env values here are
// service-wide fallbacks for single-tenant deployments.
type WhatsAppConfig struct {
	config.ConfigurationDefault

	SettingsIntegrationName string `envDefault:"WhatsApp" env:"SETTINGS_INTEGRATION_NAME"`
	SettingsIntegrationID   string `envDefault:"notification.whatsapp" env:"SETTINGS_INTEGRATION_ID"`

	ProfileServiceURI                        string `envDefault:"127.0.0.1:7005" env:"PROFILE_SERVICE_URI"`
	SettingsServiceURI                       string `envDefault:"127.0.0.1:7005" env:"SETTINGS_SERVICE_URI"`
	NotificationServiceURI                   string `envDefault:"127.0.0.1:7005" env:"NOTIFICATION_SERVICE_URI"`
	ProfileServiceWorkloadAPITargetPath      string `envDefault:"/ns/profile/sa/service-profile" env:"PROFILE_SERVICE_WORKLOAD_API_TARGET_PATH"`
	SettingsServiceWorkloadAPITargetPath     string `envDefault:"/ns/profile/sa/service-settings" env:"SETTINGS_SERVICE_WORKLOAD_API_TARGET_PATH"`
	NotificationServiceWorkloadAPITargetPath string `envDefault:"/ns/notifications/sa/service-notification" env:"NOTIFICATION_SERVICE_WORKLOAD_API_TARGET_PATH"`

	QueueWhatsAppDequeueName string `envDefault:"notifications.whatsapp.dequeue" env:"QUEUE_NOTIFICATION_WHATSAPP_DEQUEUE_NAME"`
	QueueWhatsAppDequeueURI  string `envDefault:"mem://notifications.whatsapp.de.queue" env:"QUEUE_NOTIFICATION_WHATSAPP_DEQUEUE_URI"`

	GraphAPIURL     string `envDefault:"https://graph.facebook.com" env:"WHATSAPP_GRAPH_API_URL"`
	GraphAPIVersion string `envDefault:"v21.0" env:"WHATSAPP_GRAPH_API_VERSION"`

	// AppSecret signs webhook payloads (X-Hub-Signature-256). VerifyToken answers the
	// webhook subscription handshake. Both may instead be stored per connection.
	AppSecret string `envDefault:"" env:"WHATSAPP_APP_SECRET"`
	// AccessToken (a permanent system-user token) and PhoneNumberID, when both are
	// set, send every message (single-number deployments); otherwise the connection's
	// stored credentials are used. Set them from the deployment's secret, never in
	// plain configuration.
	AccessToken   string `envDefault:"" env:"WHATSAPP_ACCESS_TOKEN"`
	PhoneNumberID string `envDefault:"" env:"WHATSAPP_PHONE_NUMBER_ID"`

	// SendRoutes maps send (tx) route ids to the phone number id each sends from
	// ("<tx route id>=<phone number id>,..."), for several numbers in one Meta app
	// sharing one access token. A route not listed sends from PhoneNumberID.
	SendRoutes string `envDefault:"" env:"WHATSAPP_SEND_ROUTES"`
	// ReceiveRoutes maps the phone number ids of this app to the receive (rx) route
	// their inbound messages go to ("<phone number id>=<rx route id>,..."). Meta sends
	// every number's events to the app's one webhook, so the number in the event
	// (metadata.phone_number_id), not the URL, picks the route. When set, a message
	// to a number not listed is dropped; when empty, the URL's route id is used.
	ReceiveRoutes string `envDefault:"" env:"WHATSAPP_RECEIVE_ROUTES"`
	VerifyToken   string `envDefault:"" env:"WHATSAPP_VERIFY_TOKEN"`

	RequestTimeoutSeconds int `envDefault:"30" env:"WHATSAPP_REQUEST_TIMEOUT_SECONDS"`

	// SenderCacheTTLSeconds is how long an inbound sender's number -> profile contact
	// resolution is reused before profile is asked again.
	SenderCacheTTLSeconds int `envDefault:"120" env:"SENDER_CONTACT_CACHE_TTL_SECONDS"`
	// SenderCreateLimitPerMinute bounds how many new senders a route resolves to
	// profile contacts a minute.
	SenderCreateLimitPerMinute int `envDefault:"120" env:"SENDER_CONTACT_CREATE_LIMIT_PER_MINUTE"`
}

// ParsePairs reads "key=value,key=value" (spaces trimmed, empty items skipped).
func ParsePairs(raw string) map[string]string {
	out := map[string]string{}
	for _, item := range strings.Split(raw, ",") {
		key, value, ok := strings.Cut(strings.TrimSpace(item), "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if ok && key != "" && value != "" {
			out[key] = value
		}
	}
	return out
}
