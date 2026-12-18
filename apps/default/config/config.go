package config

import (
	"fmt"
	"time"

	"github.com/pitabwire/frame/v3/config"
)

type NotificationConfig struct {
	config.ConfigurationDefault
	ProfileServiceURI                        string `envDefault:"127.0.0.1:7005" env:"PROFILE_SERVICE_URI"`
	TenancyServiceURI                        string `envDefault:"127.0.0.1:7003" env:"TENANCY_SERVICE_URI"`
	NotificationServiceURI                   string `envDefault:"127.0.0.1:7005" env:"NOTIFICATION_SERVICE_URI"`
	ProfileServiceWorkloadAPITargetPath      string `envDefault:"/ns/profile/sa/service-profile" env:"PROFILE_SERVICE_WORKLOAD_API_TARGET_PATH"`
	TenancyServiceWorkloadAPITargetPath      string `envDefault:"/ns/auth/sa/service-tenancy" env:"TENANCY_SERVICE_WORKLOAD_API_TARGET_PATH"`
	NotificationServiceWorkloadAPITargetPath string `envDefault:"/ns/notifications/sa/service-notification" env:"NOTIFICATION_SERVICE_WORKLOAD_API_TARGET_PATH"`

	DefaultLanguageCode string `envDefault:"en" env:"DEFAULT_LANGUAGE_CODE"`

	// SensitiveTemplates are template names whose content (one-time codes) is returned
	// only to the recipient and to internal services.
	SensitiveTemplates []string `envDefault:"template.profilev1.contact.verification" env:"SENSITIVE_TEMPLATES" envSeparator:","`

	// EventsPriorityQueueURL is the queue of the priority lane: sends using a template in
	// PriorityTemplates are processed from it, by their own consumer, instead of behind the
	// bulk backlog on EVENTS_QUEUE_URL. Empty keeps every send on EVENTS_QUEUE_URL.
	EventsPriorityQueueURL string `envDefault:"" env:"EVENTS_PRIORITY_QUEUE_URL"`
	// PriorityTemplates are the template names whose sends are latency critical (one-time
	// codes, contact verification).
	// RoutingClaimTimeout is how long a routing claim stands before the notification may
	// be claimed and routed again (a redelivered save, Release or the sweeper). Keep it
	// well above the worst queue lag: a claim ends only once a routing step ran.
	RoutingClaimTimeout time.Duration `envDefault:"15m" env:"ROUTING_CLAIM_TIMEOUT"`
	// RoutingSweepMaxAge is the oldest release the routing sweeper acts on.
	RoutingSweepMaxAge time.Duration `envDefault:"1h" env:"ROUTING_SWEEP_MAX_AGE"`
	// RetentionAge is how old a notification on an ephemeral route must be to be deleted
	// by the retention job; RetentionBatch bounds the notifications one run deletes.
	RetentionAge   time.Duration `envDefault:"720h" env:"EPHEMERAL_RETENTION_AGE"`
	RetentionBatch int           `envDefault:"5000" env:"EPHEMERAL_RETENTION_BATCH"`
	// RetentionCallers are the service names (the service_name claim) allowed to run the
	// retention endpoint. The job deletes across every tenant, so being some service
	// account is not enough.
	RetentionCallers  []string `envDefault:"service_trustage" env:"RETENTION_CALLERS" envSeparator:","`
	PriorityTemplates []string `envDefault:"template.profilev1.contact.verification" env:"PRIORITY_TEMPLATES" envSeparator:","`
	// PriorityRoutePartitionID, when set, is the partition whose WhatsApp send routes
	// carry the sign-in codes (PRIORITY_TEMPLATES sent by internal services) of every
	// partition: the platform's WhatsApp number. Email codes, and everything else, use
	// the sending partition's own routes.
	PriorityRoutePartitionID string `envDefault:"" env:"PRIORITY_ROUTE_PARTITION_ID"`
	// InboundProviderServices are the service accounts of the provider integrations
	// (their service_name claim or client id) whose inbound messages may change a
	// contact's opt-out (STOP/START). Anyone else who can call Receive cannot.
	InboundProviderServices []string `envDefault:"service_notification_whatsapp,service-notification-integration-whatsapp,service_notification_africastalking,service-notification-integration-africastalking" env:"INBOUND_PROVIDER_SERVICES" envSeparator:","`

	// RootTemplateTenantID and RootTemplatePartitionID name the partition whose
	// templates every partition falls back to when it has no copy of its own (the
	// platform root partition).
	RootTemplateTenantID    string `envDefault:"c2f4j7au6s7f91uqnojg" env:"ROOT_TEMPLATE_TENANT_ID"`
	RootTemplatePartitionID string `envDefault:"c2f4j7au6s7f91uqnokg" env:"ROOT_TEMPLATE_PARTITION_ID"`

	// EmailLayoutDefaultEnabled wraps the html email bodies of partitions without a
	// layout of their own (or an ancestor's) in the platform's built-in layout. When
	// false those bodies are sent exactly as rendered.
	EmailLayoutDefaultEnabled bool `envDefault:"true" env:"EMAIL_LAYOUT_DEFAULT_ENABLED"`
	// EmailLayoutCacheTTL bounds how long a resolved email layout is reused. A change
	// applies at once on the replica that made it and within this time on the others.
	EmailLayoutCacheTTL time.Duration `envDefault:"2m" env:"EMAIL_LAYOUT_CACHE_TTL"`
}

// MinRetentionAge is the youngest retention age accepted: a shorter one would delete
// messages people are still reading.
const MinRetentionAge = 24 * time.Hour

// MaxRetentionBatch bounds one delete transaction.
const MaxRetentionBatch = 10000

// ValidateRetention rejects a retention age under MinRetentionAge and a batch outside 1..MaxRetentionBatch.
func (c *NotificationConfig) ValidateRetention() error {
	if c.RetentionAge < MinRetentionAge {
		return fmt.Errorf("EPHEMERAL_RETENTION_AGE must be at least %s, got %s", MinRetentionAge, c.RetentionAge)
	}
	if c.RetentionBatch < 1 || c.RetentionBatch > MaxRetentionBatch {
		return fmt.Errorf("EPHEMERAL_RETENTION_BATCH must be between 1 and %d, got %d", MaxRetentionBatch, c.RetentionBatch)
	}
	return nil
}
