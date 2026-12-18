package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	"buf.build/gen/go/antinvestor/tenancy/connectrpc/go/v2/tenancy/v1/tenancyv1connect"
	tenancyv1 "buf.build/gen/go/antinvestor/tenancy/protocolbuffers/go/tenancy/v1"
	"github.com/antinvestor/service-notification/apps/default/service/layouts"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/pkg/constants"
	"github.com/antinvestor/service-notification/pkg/templating"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/frame/v3/queue"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/proto"
)

// NotificationOutQueueEvent is the event name for queuing outgoing notifications
const NotificationOutQueueEvent = "notification.out.queue"

type NotificationOutQueue struct {
	qMan     queue.Manager
	eventMan events.Manager

	profileCli profilev1connect.ProfileServiceClient
	tenancyCli tenancyv1connect.TenancyServiceClient

	notificationRepo       repository.NotificationRepository
	notificationStatusRepo repository.NotificationStatusRepository
	languageRepo           repository.LanguageRepository
	templateRepo           repository.TemplateRepository
	templateDataRepo       repository.TemplateDataRepository
	routeRepo              repository.RouteRepository

	// rootTemplates is the tenancy whose templates every partition may render.
	rootTemplates repository.TemplateOwner

	// layouts resolves the layout html email bodies are wrapped in; nil sends them as
	// rendered.
	layouts *layouts.Resolver
	// fullDocuments remembers templates already logged as full documents.
	fullDocuments sync.Map
}

// NewNotificationOutQueue creates a new NotificationOutQueue event handler
func NewNotificationOutQueue(ctx context.Context, qMan queue.Manager, eventMan events.Manager,
	profileCli profilev1connect.ProfileServiceClient, tenancyCli tenancyv1connect.TenancyServiceClient,
	notificationRepo repository.NotificationRepository, notificationStatusRepo repository.NotificationStatusRepository,
	languageRepo repository.LanguageRepository, templateRepo repository.TemplateRepository,
	templateDataRepo repository.TemplateDataRepository, routeRepo repository.RouteRepository,
	opts ...OutQueueOption) *NotificationOutQueue {

	event := &NotificationOutQueue{
		qMan:                   qMan,
		eventMan:               eventMan,
		profileCli:             profileCli,
		tenancyCli:             tenancyCli,
		notificationRepo:       notificationRepo,
		notificationStatusRepo: notificationStatusRepo,
		languageRepo:           languageRepo,
		templateRepo:           templateRepo,
		templateDataRepo:       templateDataRepo,
		routeRepo:              routeRepo,
		rootTemplates:          repository.PlatformRootTemplates(),
	}
	for _, opt := range opts {
		opt(event)
	}
	return event
}

// OutQueueOption configures the NotificationOutQueue handler.
type OutQueueOption func(*NotificationOutQueue)

// WithOutQueueRootTemplates sets the tenancy whose templates every partition may
// render (the platform root partition by default). Empty values keep the default.
func WithOutQueueRootTemplates(tenantID, partitionID string) OutQueueOption {
	return func(event *NotificationOutQueue) {
		owner := repository.TemplateOwner{TenantID: tenantID, PartitionID: partitionID}
		if owner.Valid() {
			event.rootTemplates = owner
		}
	}
}

// WithOutQueueLayouts wraps html email bodies in the partition's email layout.
func WithOutQueueLayouts(resolver *layouts.Resolver) OutQueueOption {
	return func(event *NotificationOutQueue) { event.layouts = resolver }
}

func (event *NotificationOutQueue) Name() string {
	return NotificationOutQueueEvent
}

func (event *NotificationOutQueue) PayloadType() any {
	pType := ""
	return &pType
}

func (event *NotificationOutQueue) Validate(ctx context.Context, payload any) error {
	if _, ok := payload.(*string); !ok {
		return errors.New(" payload is not of type string")
	}

	return nil
}

func (event *NotificationOutQueue) Execute(ctx context.Context, payload any) error {
	notificationID := *payload.(*string)

	logger := util.Log(ctx).WithFields(map[string]any{"type": event.Name(), "notification_id": notificationID})
	defer logger.Release()
	logger.Debug("event handler started")

	n, err := event.notificationRepo.GetByID(ctx, notificationID)
	if err != nil {
		logger.WithError(err).Warn("could not get notification from db")
		return err
	}

	nStatus, err := event.notificationStatusRepo.GetByID(ctx, n.StatusID)
	if err != nil {
		logger.WithError(err).WithField("status_id", n.StatusID).Warn("could not get status")
		return err
	}

	// A redelivered delivery step must not publish again once delivery has started.
	if nStatus.DeliveryStarted() {
		logger.WithField("status_id", nStatus.GetID()).Debug("delivery already started, skipping duplicate")
		return nil
	}

	language, err := event.languageRepo.GetByID(ctx, n.LanguageID)
	if err != nil {
		logger.WithError(err).WithField("language_id", n.LanguageID).Warn("could not get language")
		return err
	}

	templateMap, err := event.extendWithSupportContacts(ctx, n)
	if err != nil {
		logger.WithError(err).Error("could not extend message with support information")
		return err
	}

	templateMap, err = event.formatOutboundNotification(ctx, logger, n, templateMap)
	if errors.Is(err, errLayoutUnavailable) {
		// Transient (database or tenancy service): retry rather than fail the send.
		logger.WithError(err).Warn("could not resolve the email layout")
		return err
	}
	if err != nil {
		logger.WithError(err).Error("could not format outbound notification")

		nStatus = &models.NotificationStatus{
			NotificationID: n.GetID(),
			State:          int32(commonv1.STATE_INACTIVE),
			Status:         int32(commonv1.STATUS_FAILED),
			Extra: data.JSONMap{
				"error": err.Error(),
				"step":  "format_outbound_notification",
			},
		}

		nStatus.GenID(ctx)
		return event.eventMan.Emit(ctx, NotificationStatusSaveEvent, nStatus)
	}

	apiNotification := n.ToAPI(nStatus, language, templateMap)

	binaryProto, err := proto.Marshal(apiNotification)
	if err != nil {
		logger.WithError(err).Error("could not marshal notification")

		nStatus = &models.NotificationStatus{
			NotificationID: n.GetID(),
			State:          int32(commonv1.STATE_INACTIVE),
			Status:         int32(commonv1.STATUS_FAILED),
			Extra: data.JSONMap{
				"error": err.Error(),
				"step":  "marshal_notification",
			},
		}

		nStatus.GenID(ctx)

		return event.eventMan.Emit(ctx, NotificationStatusSaveEvent, nStatus)
	}

	metadata := map[string]string{
		constants.TenantIDHeaderName:    n.TenantID,
		constants.PartitionIDHeaderName: n.PartitionID,
		constants.RouteIDHeaderName:     n.RouteID,
	}
	event.addRouteOwner(ctx, logger, n.RouteID, metadata)

	// Queue a message for further processing by peripheral services
	err = publishToRoute(ctx, event.qMan, event.routeRepo, n.GetID(), n.RouteID, binaryProto, metadata)
	if err != nil {
		return routeFailure(ctx, logger, event.eventMan, n, err)
	}

	nStatus = &models.NotificationStatus{
		NotificationID: n.GetID(),
		State:          int32(commonv1.STATE_ACTIVE),
		Status:         int32(commonv1.STATUS_IN_PROCESS),
		Extra: data.JSONMap{
			"step": "queued_for_delivery",
		},
	}

	nStatus.GenID(ctx)

	// The message is already on the route's queue. Failing here would redeliver this step
	// and publish it again (the skip above only sees IN_PROCESS once this status is
	// saved), so a lost status is logged, not retried: the integration's own reports
	// move the status on.
	//
	// Remaining window (at-least-once): two deliveries of this step running at the same
	// time, both before this status is saved, both publish. The routing claim makes
	// such duplicates rare (only queue redelivery of this one step).
	if err = event.eventMan.Emit(ctx, NotificationStatusSaveEvent, nStatus); err != nil {
		logger.WithError(err).Error("published, but could not emit the in-process status")
	}

	logger.Debug("event handler completed successfully")
	return nil
}

// addRouteOwner names the partition that owns the route, read from the stored route: the
// integration looks the route's credentials up there. The message still goes out when the
// route cannot be read; the integration then uses the notification's own partition.
func (event *NotificationOutQueue) addRouteOwner(ctx context.Context, logger *util.LogEntry, routeID string,
	metadata map[string]string) {
	if routeID == "" {
		return
	}
	route, err := event.routeRepo.GetByID(repository.SystemScope(ctx, "partition owning a send route"), routeID)
	if err != nil {
		logger.WithError(err).WithField("route_id", routeID).Warn("could not read the partition owning the route")
		return
	}
	metadata[constants.RouteTenantIDHeaderName] = route.TenantID
	metadata[constants.RoutePartitionIDHeaderName] = route.PartitionID
}

func (event *NotificationOutQueue) formatOutboundNotification(ctx context.Context, logger *util.LogEntry, n *models.Notification, templateMap map[string]string) (map[string]string, error) {

	if templateMap == nil {
		templateMap = map[string]string{}
	}

	if n.Message != "" {
		templateMap[models.MessageBodyDefaultKey] = n.Message
		return templateMap, nil
	}

	if n.TemplateID == "" {
		return nil, errors.New("no template id specified and no message body supplied")
	}

	// The template was resolved for the sender's partition when the notification was
	// queued and may be the root partition's shared copy, which the notification's own
	// tenancy cannot read; it is read by id under the system scope.
	tmplCtx := repository.SystemScope(ctx, "render the template a notification was queued with")
	tmpl, err := event.templateRepo.GetByID(tmplCtx, n.TemplateID)
	if err != nil {
		logger.WithError(err).WithField("template_id", n.TemplateID).Error("could not get template")
		return nil, err
	}
	if err = event.checkTemplateTenancy(n, tmpl); err != nil {
		logger.WithError(err).WithFields(map[string]any{
			"template_id":            tmpl.GetID(),
			"template_partition":     tmpl.PartitionID,
			"notification_partition": n.PartitionID,
		}).Error("refusing to render a template from another partition")
		return nil, err
	}

	tmplDataList, err := event.templateDataFor(tmplCtx, n)
	if err != nil {
		logger.WithError(err).WithFields(map[string]any{
			"template_id": n.TemplateID,
			"language_id": n.LanguageID,
		}).Error("could not get template data")
		return nil, err
	}

	if len(tmplDataList) == 0 {
		return nil, fmt.Errorf("template %s has no content for language %s", n.TemplateID, n.LanguageID)
	}

	for _, templateData := range tmplDataList {
		body, renderErr := renderTemplate(templateData.Type, templateData.Detail, n.Payload)
		if renderErr != nil {
			return nil, renderErr
		}
		templateMap[templateData.Type] = body

		if templateData.Subject != "" {
			subject, subjectErr := renderTemplate(models.ExtraKeySubject, templateData.Subject, n.Payload)
			if subjectErr != nil {
				return nil, subjectErr
			}
			templateMap[models.ExtraKeySubject] = subject
		}
	}

	if err = event.applyLayout(ctx, logger, n, tmpl, templateMap); err != nil {
		return nil, err
	}

	if n.NotificationType != models.RouteTypeWhatsAppForm {
		return templateMap, nil
	}

	// WhatsApp business-initiated messages need a Meta-approved template; carry its
	// definition (template.extra["whatsapp"]) to the integration so it can send one.
	if waDef, ok := tmpl.Extra[models.RouteTypeWhatsAppForm]; ok && waDef != nil {
		encoded, encErr := json.Marshal(waDef)
		if encErr != nil {
			return nil, fmt.Errorf("template %s has an invalid whatsapp definition: %w", tmpl.Name, encErr)
		}
		templateMap[models.ExtraKeyWhatsAppTemplate] = string(encoded)
	}

	return templateMap, nil
}

// errLayoutUnavailable marks a failure to resolve the email layout, which is
// retried instead of failing the notification.
var errLayoutUnavailable = errors.New("email layout unavailable")

// LayoutOptOutKey is the template extra that, set to LayoutOptOutNone, sends the
// template's html body without the partition's layout.
const (
	LayoutOptOutKey  = "layout"
	LayoutOptOutNone = "none"
)

// applyLayout puts a rendered html body in the layout of the notification's
// partition and adds the layout's text header and footer to an email's text body.
//
// A template whose html body is already a full document (it has <html> or <body>,
// or a doctype) is sent as is, text part included: wrapping it would nest documents,
// and extracting its body would drop its own head styles and branding. Such templates are logged once per process so
// they can be moved to content-only bodies. A template whose extra has layout:
// "none" is never wrapped.
//
// Only email notifications are wrapped, and only they resolve a layout: an SMS,
// WhatsApp or other notification is sent exactly as rendered even when its template
// also has an html body, and does not depend on the layout store or the tenancy
// service. EMAIL_LAYOUT_DEFAULT_ENABLED=false turns off only the platform's
// built-in layout; a layout saved by the partition or an ancestor still applies,
// so email layouts are resolved either way.
func (event *NotificationOutQueue) applyLayout(ctx context.Context, logger *util.LogEntry, n *models.Notification,
	tmpl *models.Template, templateMap map[string]string) error {
	if event.layouts == nil || n.NotificationType != models.RouteTypeEmailForm || layoutOptedOut(tmpl) {
		return nil
	}
	htmlBody, hasHTML := templateMap[models.MessageBodyHTMLKey]
	textBody, hasText := templateMap[models.MessageBodyTextKey]
	if hasHTML && templating.IsFullDocument(htmlBody) {
		if _, logged := event.fullDocuments.LoadOrStore(tmpl.GetID(), struct{}{}); !logged {
			logger.WithFields(map[string]any{"template_id": tmpl.GetID(), "template_name": tmpl.Name}).
				Info("html template body is a full document; sending it without the partition's email layout")
		}
		return nil
	}
	if !hasHTML && !hasText {
		return nil
	}

	resolved, err := event.layouts.Resolve(ctx, n.TenantID, n.PartitionID)
	if err != nil {
		return fmt.Errorf("%w: %w", errLayoutUnavailable, err)
	}
	if !resolved.Wraps() {
		return nil
	}
	subject := templateMap[models.ExtraKeySubject]
	fields := map[string]any{"layout_source": resolved.Source, "layout_partition": resolved.PartitionID,
		"layout_version": resolved.Version}
	if hasHTML {
		// A stored layout was validated when it was saved; if it still fails to render,
		// the body goes out as rendered rather than not at all.
		if wrapped, wrapErr := templating.WrapHTML(resolved.Layout, htmlBody, subject); wrapErr != nil {
			logger.WithError(wrapErr).WithFields(fields).Error("email layout failed to render; sending the body without it")
		} else {
			templateMap[models.MessageBodyHTMLKey] = wrapped
		}
	}
	if hasText {
		if wrapped, wrapErr := templating.WrapText(resolved.Layout, textBody, subject); wrapErr != nil {
			logger.WithError(wrapErr).WithFields(fields).Error("email layout text failed to render; sending the text without it")
		} else {
			templateMap[models.MessageBodyTextKey] = wrapped
		}
	}
	return nil
}

func layoutOptedOut(tmpl *models.Template) bool {
	if tmpl == nil {
		return false
	}
	v, ok := tmpl.Extra[LayoutOptOutKey].(string)
	return ok && strings.EqualFold(strings.TrimSpace(v), LayoutOptOutNone)
}

// errTemplateTenancy is returned when a notification refers to a template of a
// partition it may not use.
var errTemplateTenancy = errors.New("template belongs to another partition")

// checkTemplateTenancy allows a notification to render only a template of its own
// tenancy or of the root partition. Sends resolve templates that way already; this
// keeps a template id that points elsewhere (a stale or forged row, the legacy
// lookup) from being rendered. A notification without tenancy (security disabled)
// is not checked.
func (event *NotificationOutQueue) checkTemplateTenancy(n *models.Notification, tmpl *models.Template) error {
	if n.TenantID == "" && n.PartitionID == "" {
		return nil
	}
	owner := repository.TemplateOwner{TenantID: tmpl.TenantID, PartitionID: tmpl.PartitionID}
	if owner == (repository.TemplateOwner{TenantID: n.TenantID, PartitionID: n.PartitionID}) || owner == event.rootTemplates {
		return nil
	}
	return fmt.Errorf("template %s (%s): %w", tmpl.Name, tmpl.GetID(), errTemplateTenancy)
}

// templateDataFor returns the notification's template bodies in its language: by
// language id, else by language code, since a template from another partition (the
// root partition's shared copy) is stored against that partition's language row.
func (event *NotificationOutQueue) templateDataFor(ctx context.Context, n *models.Notification) ([]*models.TemplateData, error) {
	list, err := event.templateDataRepo.GetByTemplateIDAndLanguage(ctx, n.LanguageID, n.TemplateID)
	if err != nil || len(list) > 0 {
		return list, err
	}
	language, err := event.languageRepo.GetByID(ctx, n.LanguageID)
	if err != nil {
		if data.ErrorIsNoRows(err) {
			return nil, nil
		}
		return nil, err
	}
	return event.templateDataRepo.GetByTemplateIDAndLanguageCode(ctx, language.Code, n.TemplateID)
}

// renderTemplate executes one template body against the notification payload.
// See package templating for how html bodies escape and sanitise values.
func renderTemplate(name, body string, payload data.JSONMap) (string, error) {
	return templating.Render(name, body, payload)
}

func (event *NotificationOutQueue) extendWithSupportContacts(ctx context.Context, n *models.Notification) (map[string]string, error) {

	templateMap := make(map[string]string)

	if n.GetPartitionID() == "" {
		return templateMap, nil
	}

	resp, err := event.tenancyCli.GetPartition(ctx, &tenancyv1.GetPartitionRequest{Id: n.GetPartitionID()})
	if err != nil {
		return nil, err
	}

	partition := resp.GetData()
	properties := (&data.JSONMap{}).FromProtoStruct(partition.GetProperties())
	contacts, ok := properties["support_contacts"]
	if ok {
		supportContacts, sOk := contacts.(map[string]any)
		if sOk {

			for k, v := range supportContacts {
				templateMap["support_"+k] = v.(string)
			}
		}
	}

	return templateMap, nil
}
