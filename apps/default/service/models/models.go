package models

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/pkg/attachment"
	"github.com/antinvestor/service-notification/pkg/templating"
	"github.com/antinvestor/service-notification/pkg/utility"
	"github.com/pitabwire/frame/v3/data"
	"github.com/rs/xid"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	RouteModeTransmit   = "tx"
	RouteModeReceive    = "rx"
	RouteModeTransceive = "trx"

	RouteTypeAny          = "any"
	RouteTypeEmailForm    = "email"
	RouteTypeSMSForm      = "sms"
	RouteTypeWhatsAppForm = "whatsapp"

	// MessageBodyTextKey and MessageBodyDefaultKey are channel-agnostic template body types.
	MessageBodyTextKey    = "text"
	MessageBodyDefaultKey = "default"
	// MessageBodyHTMLKey is the HTML email body type; it is rendered with html/template.
	MessageBodyHTMLKey = templating.HTMLBodyType

	// ExtraKeyWhatsAppTemplate carries the JSON-encoded WhatsApp template definition
	// (template.extra["whatsapp"]) to the WhatsApp integration.
	ExtraKeyWhatsAppTemplate = "whatsapp_template"
	// ExtraKeySubject carries the rendered subject for channels that use one.
	ExtraKeySubject = templating.SubjectKind
	// ExtraKeySupportPrefix prefixes partition support contacts merged into the message map.
	ExtraKeySupportPrefix = "support_"
)

// messageBodyFallbackOrder lists channel-agnostic body types tried after the exact
// notification type, in order, before any remaining channel body is used.
var messageBodyFallbackOrder = []string{MessageBodyTextKey, MessageBodyDefaultKey, RouteTypeSMSForm}

// SelectMessageBody picks the rendered body for a notification type from the
// rendered message map: exact type, then text, default, sms, then any channel body.
// Keys that are not channel bodies (subject, support contacts, template metadata) are ignored.
func SelectMessageBody(notificationType string, message map[string]string) string {
	if len(message) == 0 {
		return ""
	}
	if body, ok := message[notificationType]; ok && notificationType != "" {
		return body
	}
	for _, key := range messageBodyFallbackOrder {
		if body, ok := message[key]; ok {
			return body
		}
	}
	for _, key := range []string{RouteTypeWhatsAppForm, RouteTypeEmailForm, RouteTypeAny} {
		if body, ok := message[key]; ok {
			return body
		}
	}
	return ""
}

// Language Our simple table holding all the supported languages
type Language struct {
	data.BaseModel
	Name        string `gorm:"type:varchar(50)"`
	Code        string `gorm:"type:varchar(10)"`
	Description string `gorm:"type:text"`
}

func (l *Language) ToApi() *notificationv1.Language {

	extraData, _ := structpb.NewStruct(map[string]any{"description": l.Description})

	return &notificationv1.Language{
		Id:    l.GetID(),
		Code:  l.Code,
		Name:  l.Name,
		Extra: extraData,
	}
}

// Template Table holds the template details
type Template struct {
	data.BaseModel

	Name  string `gorm:"type:varchar(255)"`
	Extra data.JSONMap
}

func (t *Template) ToApi(templateDataList []*notificationv1.TemplateData) *notificationv1.Template {

	return &notificationv1.Template{
		Id:    t.GetID(),
		Name:  t.Name,
		Data:  templateDataList,
		Extra: t.Extra.ToProtoStruct(),
	}
}

type TemplateData struct {
	data.BaseModel

	TemplateID string `gorm:"type:varchar(50);unique_index:uq_template_by_type"`
	LanguageID string `gorm:"type:varchar(50);unique_index:uq_template_by_type"`
	Type       string `gorm:"type:varchar(10);unique_index:uq_template_by_type"`
	Detail     string `gorm:"type:text"`
	Subject    string `gorm:"type:varchar(250)"`
}

func (td *TemplateData) ToApi(language *notificationv1.Language) *notificationv1.TemplateData {

	tData := &notificationv1.TemplateData{
		Id:       td.GetID(),
		Type:     td.Type,
		Detail:   td.Detail,
		Language: language,
	}

	return tData
}

// Notification table holding all the payload of message in transit in and out of the system
type Notification struct {
	data.BaseModel

	ParentID string `gorm:"type:varchar(50)"`

	SenderProfileID   string `gorm:"type:varchar(250)"`
	SenderProfileType string `gorm:"type:varchar(50)"`
	SenderContactID   string `gorm:"type:varchar(50)"`

	RecipientProfileID   string `gorm:"type:varchar(50)"`
	RecipientProfileType string `gorm:"type:varchar(50)"`
	RecipientContactID   string `gorm:"type:varchar(50)"`

	RouteID  string `gorm:"type:varchar(50)"`
	OutBound bool

	LanguageID string `gorm:"type:varchar(50)"`
	TemplateID string `gorm:"type:varchar(50)"`

	// NotificationType is the channel (email, sms, whatsapp…) or a producer's own label
	// (billing sends "billing_document"); routing replaces a label with the channel.
	NotificationType string `gorm:"type:varchar(64)"`
	Message          string `gorm:"type:text"`
	Payload          data.JSONMap

	ReleasedAt  *time.Time
	State       int32
	TransientID string `gorm:"type:varchar(50)"`
	ExternalID  string `gorm:"type:varchar(50)"`

	StatusID string `gorm:"type:varchar(50)"`
	Priority int32

	// ReceivedAt is when the database first stored the row: its default, never set by the
	// application, so no caller's clock or chosen id can move it. Retention goes by it, not
	// by created_at, which Frame derives from the row's id and which an inbound id can
	// therefore choose. Neither readable nor writable here: a readable defaulted column is
	// added to every INSERT's RETURNING, which would fail every save on a new pod until
	// the migration has added the column. Retention reads it with raw SQL.
	ReceivedAt time.Time `gorm:"->:false;<-:false;not null;default:now()"`

	// AttachmentsTrusted records that the caller was trusted to send attachments (the
	// "ics" calendar): an internal or service caller. Set by the server at Send only.
	AttachmentsTrusted bool `gorm:"not null;default:false"`

	// OptOutExempt records that the send ignores channel opt-outs: a latency-critical
	// template (the sign-in code) sent by an internal service. Set by the server at
	// Send only.
	OptOutExempt bool `gorm:"not null;default:false"`

	// Routing markers, written only by the server (never from client input).
	// RoutingClaimedAt is when routing was last claimed (save, Release or sweeper), nil
	// once a claim is given back; RoutingClaimed records that routing was ever claimed
	// (rows from before the markers never were); RoutedAt is when a routing step handed
	// the notification to delivery, or a final status ended it; RoutingAttempts counts
	// routing steps emitted.
	RoutingClaimedAt *time.Time
	RoutingClaimed   bool `gorm:"not null;default:false"`
	RoutedAt         *time.Time
	RoutingAttempts  int `gorm:"not null;default:0"`
}

func (model *Notification) IsReleased() bool {
	return model.ReleasedAt != nil && !model.ReleasedAt.IsZero()
}

func NotificationFromAPI(ctx context.Context, notification *notificationv1.Notification) *Notification {
	if notification == nil {
		return nil
	}

	model := &Notification{
		ParentID:         notification.GetParentId(),
		TransientID:      notification.GetId(),
		TemplateID:       notification.GetTemplate(),
		LanguageID:       notification.GetLanguage(),
		NotificationType: notification.GetType(),
		Message:          notification.GetData(),
		OutBound:         notification.GetOutBound(),
		RouteID:          notification.GetRouteId(),
		Priority:         int32(notification.GetPriority()),
	}

	model.ID = notification.GetId()

	if notification.GetPayload() != nil {
		model.Payload = (&data.JSONMap{}).FromProtoStruct(notification.GetPayload())
	}

	if source := notification.GetSource(); source != nil {
		model.SenderProfileID = source.GetProfileId()
		model.SenderProfileType = source.GetProfileType()
		model.SenderContactID = source.GetContactId()
	}

	if recipient := notification.GetRecipient(); recipient != nil {
		model.RecipientProfileID = recipient.GetProfileId()
		model.RecipientProfileType = recipient.GetProfileType()
		model.RecipientContactID = recipient.GetContactId()
	}

	model.GenID(ctx)
	if model.ValidXID(notification.GetId()) {
		model.ID = notification.GetId()
	}

	return model
}

func (model *Notification) ToAPI(status *NotificationStatus, language *Language, message map[string]string) *notificationv1.Notification {

	extra := data.JSONMap{}
	extra["tenant_id"] = model.TenantID
	extra["partition_id"] = model.PartitionID
	extra["access_id"] = model.AccessID

	if model.IsReleased() {
		extra["ReleaseDate"] = model.ReleasedAt.String()
	}

	if len(message) != 0 {
		if model.Message == "" {
			model.Message = SelectMessageBody(model.NotificationType, message)
		}

		for key, val := range message {
			extra[key] = val
		}
	}

	// Set after the template parts, so no template content can claim the mark.
	delete(extra, attachment.ExtraKeyTrusted)
	if model.AttachmentsTrusted {
		extra[attachment.ExtraKeyTrusted] = "true"
	}

	languageCode := ""
	if language != nil {
		languageCode = language.Code
	}

	source := &commonv1.ContactLink{
		ProfileType: model.SenderProfileType,
		ProfileId:   model.SenderProfileID,
		ContactId:   model.SenderContactID,
	}

	recipient := &commonv1.ContactLink{
		ProfileType: model.RecipientProfileType,
		ProfileId:   model.RecipientProfileID,
		ContactId:   model.RecipientContactID,
	}

	notification := notificationv1.Notification{
		Id:          model.ID,
		Source:      source,
		Recipient:   recipient,
		Type:        model.NotificationType,
		Template:    model.TemplateID,
		Payload:     model.Payload.ToProtoStruct(),
		Data:        model.Message,
		Language:    languageCode,
		OutBound:    model.OutBound,
		AutoRelease: model.IsReleased(),
		RouteId:     model.RouteID,
		ParentId:    model.ParentID,
		Status:      status.ToAPI(),
		Extras:      extra.ToProtoStruct(),
		Priority:    notificationv1.PRIORITY(model.Priority),
	}
	return &notification
}

// NotificationStatus table holding all the statuses of notifications in our system
type NotificationStatus struct {
	data.BaseModel
	NotificationID string `gorm:"type:varchar(50)"`

	TransientID string `gorm:"type:varchar(50)"`
	ExternalID  string `gorm:"type:varchar(50)"`
	Extra       data.JSONMap
	State       int32
	Status      int32
}

// InitialStatusID is the id of a notification's first status, derived from the
// notification id so a redelivered save finds the status it already wrote. It is a valid
// xid (frame derives created_at from ids): the notification's 4-byte timestamp, so it
// sorts with the notification, followed by 8 bytes of a hash of the notification id.
func InitialStatusID(notificationID string) string {
	return derivedStatusID("initial-status:", notificationID)
}

// FailedSaveStatusID is the id of the failed status recorded for a notification that
// could not be stored, derived like InitialStatusID so a redelivery records it once.
func FailedSaveStatusID(notificationID string) string {
	return derivedStatusID("failed-save:", notificationID)
}

func derivedStatusID(kind, notificationID string) string {
	var raw [12]byte
	sum := sha256.Sum256([]byte(kind + notificationID))
	copy(raw[:], sum[:])
	if parent, err := xid.FromString(notificationID); err == nil {
		copy(raw[:4], parent[:4])
	}
	id, _ := xid.FromBytes(raw[:]) // 12 bytes always form an xid
	return id.String()
}

// NewInitialStatus is the status a notification is created with: queued for an outbound
// send, unknown for an inbound message.
func NewInitialStatus(n *Notification) *NotificationStatus {
	status := commonv1.STATUS_UNKNOWN
	if n.OutBound {
		status = commonv1.STATUS_QUEUED
	}
	st := &NotificationStatus{
		NotificationID: n.GetID(),
		TransientID:    n.TransientID,
		State:          int32(commonv1.STATE_CREATED),
		Status:         int32(status),
		Extra:          data.JSONMap{},
	}
	st.ID = InitialStatusID(n.GetID())
	st.TenantID = n.TenantID
	st.PartitionID = n.PartitionID
	st.AccessID = n.AccessID
	return st
}

// statusProgress orders statuses along a notification's lifecycle.
var statusProgress = map[commonv1.STATUS]int{
	commonv1.STATUS_UNKNOWN:    0,
	commonv1.STATUS_QUEUED:     1,
	commonv1.STATUS_IN_PROCESS: 2,
}

// IsFinal reports whether the status is final (successful or failed).
func (model *NotificationStatus) IsFinal() bool {
	return model.isFinal()
}

func (model *NotificationStatus) isFinal() bool {
	s := commonv1.STATUS(model.Status)
	return s == commonv1.STATUS_SUCCESSFUL || s == commonv1.STATUS_FAILED
}

// DeliveryStarted reports whether the send was handed to its route: in process, or final.
func (model *NotificationStatus) DeliveryStarted() bool {
	return commonv1.STATUS(model.Status) == commonv1.STATUS_IN_PROCESS || model.isFinal()
}

// StatusExtraProviderTime is the status extra holding the provider's event time
// (RFC 3339), when an integration reports one. It orders conflicting final statuses.
const StatusExtraProviderTime = "provider_time"

// Supersedes reports whether model may replace current as a notification's status. Status
// events are redelivered and processed concurrently, so they arrive in any order; the
// notification must keep the furthest status reached and settle the same way whatever
// the arrival order:
//
//   - The same status (a redelivery) always applies.
//   - A final status (successful or failed) replaces any non-final one; nothing
//     non-final replaces a final one.
//   - Between final statuses, SUCCESSFUL wins over FAILED: a late failure report does
//     not undo a delivery. FAILED replaces SUCCESSFUL only when both carry a provider
//     event time (StatusExtraProviderTime) and the failure's is later. Repeated
//     reports of the same outcome apply.
//   - Otherwise status, then state, must not move backwards.
func (model *NotificationStatus) Supersedes(current *NotificationStatus) bool {
	if current == nil || current.GetID() == model.GetID() {
		return true
	}
	if model.isFinal() || current.isFinal() {
		return model.supersedesFinal(current)
	}
	next, cur := statusProgress[commonv1.STATUS(model.Status)], statusProgress[commonv1.STATUS(current.Status)]
	if next != cur {
		return next > cur
	}
	return model.State >= current.State
}

func (model *NotificationStatus) supersedesFinal(current *NotificationStatus) bool {
	switch {
	case !model.isFinal():
		return false
	case !current.isFinal():
		return true
	case model.Status == current.Status:
		return true
	case commonv1.STATUS(model.Status) == commonv1.STATUS_SUCCESSFUL:
		return true
	default: // FAILED over SUCCESSFUL
		failedAt, okFailed := model.providerTime()
		succeededAt, okSucceeded := current.providerTime()
		return okFailed && okSucceeded && failedAt.After(succeededAt)
	}
}

func (model *NotificationStatus) providerTime() (time.Time, bool) {
	raw := model.Extra.GetString(StatusExtraProviderTime)
	if raw == "" {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	return at, err == nil
}

func (model *NotificationStatus) ToAPI() *commonv1.StatusResponse {

	if model == nil {
		return nil
	}

	extraData := data.JSONMap{
		"CreatedAt": model.CreatedAt.String(),
		"StatusID":  model.ID,
	}
	extraData = extraData.Update(model.Extra)

	status := commonv1.StatusResponse{
		Id:          model.NotificationID,
		State:       commonv1.STATE(model.State),
		Status:      commonv1.STATUS(model.Status),
		TransientId: model.TransientID,
		ExternalId:  model.ExternalID,
		Extras:      extraData.ToProtoStruct(),
	}

	return &status
}

// Route Our simple table holding all the payload of message in transit in and out of the system
type Route struct {
	data.BaseModel

	CounterID   string `gorm:"type:varchar(50)"`
	Name        string `gorm:"type:varchar(50)"`
	Description string `gorm:"type:text"`
	RouteType   string `gorm:"type:varchar(10)"`
	Mode        string `gorm:"type:varchar(10)"`
	Uri         string `gorm:"type:varchar(255)"`
	// Ephemeral marks a route whose notifications are conversation traffic, not records:
	// the retention job deletes them (and their statuses) once they are old enough.
	// Neither readable nor writable here, for the same reason as Notification.ReceivedAt:
	// routes keep working on the old schema until the migration has run. It is set by SQL
	// (GitOps) and read by the retention queries.
	Ephemeral bool `gorm:"->:false;<-:false;not null;default:false"`
}

// StatusExtraFallbackChannel is the status extra key an integration sets, together with
// STATUS_FAILED, to request one more delivery attempt on a different channel.
const StatusExtraFallbackChannel = "fallback_channel"

// StatusExtraFallbackNotificationID records on the failed parent's status the id of the
// child notification created for the fallback channel.
const StatusExtraFallbackNotificationID = "fallback_notification_id"

// IsFallback reports whether n is the fallback child NewFallbackNotification built for
// its parent (and not, for example, a reply to an inbound message).
func (n *Notification) IsFallback() bool {
	return n.ParentID != "" && n.GetID() == utility.DeterministicID("fb", n.ParentID)
}

// NewFallbackNotification builds the child notification that retries a failed outbound
// parent on the given channel. It copies the parties, content and partition scope, links
// back through ParentID and is released immediately so it routes without another release.
func NewFallbackNotification(ctx context.Context, parent *Notification, channel string) *Notification {
	now := time.Now()
	child := &Notification{
		ParentID:             parent.GetID(),
		SenderProfileID:      parent.SenderProfileID,
		SenderProfileType:    parent.SenderProfileType,
		SenderContactID:      parent.SenderContactID,
		RecipientProfileID:   parent.RecipientProfileID,
		RecipientProfileType: parent.RecipientProfileType,
		RecipientContactID:   parent.RecipientContactID,
		OutBound:             true,
		LanguageID:           parent.LanguageID,
		TemplateID:           parent.TemplateID,
		NotificationType:     channel,
		Message:              parent.Message,
		Payload:              parent.Payload.Copy(),
		ReleasedAt:           &now,
		Priority:             parent.Priority,
		// A sign-in code stays exempt from opt-outs on its fallback channel: a code
		// WhatsApp could not deliver (131026) must still reach the person by SMS.
		OptOutExempt: parent.OptOutExempt,
	}
	child.TenantID = parent.TenantID
	child.PartitionID = parent.PartitionID
	child.AccessID = parent.AccessID
	// One fallback per parent, ever: a deterministic id makes redelivered status events and
	// duplicate provider webhooks collapse onto the same child through the save handler's
	// duplicate-key guard.
	child.ID = utility.DeterministicID("fb", parent.GetID())
	child.GenID(ctx)
	return child
}

// Email layout actions recorded on each version.
const (
	LayoutActionSaved      = "saved"
	LayoutActionRolledBack = "rolled_back"
	LayoutActionDeleted    = "deleted"
)

// EmailLayout is one version of a partition's email layout. Versions are only ever
// appended: a save, a rollback (a copy of an older version) and a delete (a marker
// without content) each add the partition's next version, so the table is also the
// audit trail of layout changes (CreatedBy is the profile that made the change).
// The partition's layout is its highest version, unless that version is a delete.
type EmailLayout struct {
	data.BaseModel

	// LayoutVersion numbers a partition's versions from 1.
	LayoutVersion int `gorm:"not null"`
	// VersionKey is tenant_id/partition_id/layout_version: unique, so two concurrent
	// changes cannot both write the same version.
	VersionKey string `gorm:"type:varchar(160);not null;uniqueIndex"`
	Action     string `gorm:"type:varchar(20);not null"`
	// SourceVersion is the version a rollback copied.
	SourceVersion int
	HTML          string `gorm:"type:text"`
	TextHeader    string `gorm:"type:text"`
	TextFooter    string `gorm:"type:text"`
	Brand         data.JSONMap
}

// TableName keeps the layout versions in email_layouts.
func (*EmailLayout) TableName() string { return "email_layouts" }

// EmailLayoutVersionKey is the unique key of a partition's layout version.
func EmailLayoutVersionKey(tenantID, partitionID string, version int) string {
	return fmt.Sprintf("%s/%s/%d", tenantID, partitionID, version)
}

// ContactOptOut records that a contact asked the platform to stop messaging it on a
// channel (an inbound STOP). It is global: one row per (contact, channel), honoured by
// every partition, and read and written under the system scope.
type ContactOptOut struct {
	data.BaseModel

	ContactID string `gorm:"type:varchar(50);not null;uniqueIndex:uq_contact_opt_outs_contact_channel,priority:1"`
	Channel   string `gorm:"type:varchar(20);not null;uniqueIndex:uq_contact_opt_outs_contact_channel,priority:2"`
	// Keyword is the normalised keyword that opted the contact out.
	Keyword string `gorm:"type:varchar(30)"`
	// NotificationID is the inbound notification that carried the keyword.
	NotificationID string `gorm:"type:varchar(50)"`
}

// TableName keeps opt-outs in contact_opt_outs.
func (*ContactOptOut) TableName() string { return "contact_opt_outs" }
