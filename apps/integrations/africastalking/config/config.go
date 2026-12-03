package config

import (
	"github.com/pitabwire/frame/v3/config"
)

type AfricasTalkingConfig struct {
	config.ConfigurationDefault

	SettingsIntegrationName string `envDefault:"Africastalking" env:"SETTINGS_INTEGRATION_NAME"`
	SettingsIntegrationID   string `envDefault:"Default" env:"SETTINGS_INTEGRATION_ID"`

	ProfileServiceURI                        string `envDefault:"127.0.0.1:7005" env:"PROFILE_SERVICE_URI"`
	SettingsServiceURI                       string `envDefault:"127.0.0.1:7005" env:"SETTINGS_SERVICE_URI"`
	TenancyServiceURI                        string `envDefault:"127.0.0.1:7003" env:"TENANCY_SERVICE_URI"`
	NotificationServiceURI                   string `envDefault:"127.0.0.1:7005" env:"NOTIFICATION_SERVICE_URI"`
	ProfileServiceWorkloadAPITargetPath      string `envDefault:"/ns/profile/sa/service-profile" env:"PROFILE_SERVICE_WORKLOAD_API_TARGET_PATH"`
	SettingsServiceWorkloadAPITargetPath     string `envDefault:"/ns/profile/sa/service-settings" env:"SETTINGS_SERVICE_WORKLOAD_API_TARGET_PATH"`
	NotificationServiceWorkloadAPITargetPath string `envDefault:"/ns/notifications/sa/service-notification" env:"NOTIFICATION_SERVICE_WORKLOAD_API_TARGET_PATH"`

	// Africans talking configuration
	QueueATDequeueName string `envDefault:"africastalking.natifications.dequeue" env:"QUEUE_NOTIFICATION_AFRICASTALKING_DEQUEUE_NAME"`
	QueueATDequeueURI  string `envDefault:"mem://africastalking.natifications.de.queue" env:"QUEUE_NOTIFICATION_AFRICASTALKING_DEQUEUE_URI"`

	ATServerURL string `envDefault:"https://api.africastalking.com/version1/messaging/bulk" env:"AT_SERVER_URL"`

	// SenderCacheTTLSeconds is how long an incoming sender's number -> profile contact
	// resolution is reused before profile is asked again.
	SenderCacheTTLSeconds int `envDefault:"120" env:"SENDER_CONTACT_CACHE_TTL_SECONDS"`
	// SenderCreateLimitPerMinute bounds how many new senders a route resolves to
	// profile contacts a minute.
	SenderCreateLimitPerMinute int `envDefault:"120" env:"SENDER_CONTACT_CREATE_LIMIT_PER_MINUTE"`
	// CallbackToken authenticates Africa's Talking callbacks: the callback URL set in
	// the AT dashboard ends in ?token=<it>. Unset, each route's stored credential
	// callback_token is used; a route with neither refuses every callback (503).
	CallbackToken string `envDefault:"" env:"AFRICASTALKING_CALLBACK_TOKEN"`
}
