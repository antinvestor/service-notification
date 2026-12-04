package business

import (
	"context"
	"strconv"
	"strings"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	"buf.build/gen/go/antinvestor/tenancy/connectrpc/go/v2/tenancy/v1/tenancyv1connect"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/default/service/events"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/pkg/attachment"
	"github.com/antinvestor/service-notification/pkg/templating"
	"github.com/pitabwire/frame/v3/data"
	fevents "github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/telemetry"
	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"
)

type NotificationBusiness interface {
	QueueOut(ctx context.Context, out *notificationv1.Notification) (*commonv1.StatusResponse, error)
	QueueIn(ctx context.Context, in *notificationv1.Notification) (*commonv1.StatusResponse, error)
	Status(ctx context.Context, status *commonv1.StatusRequest) (*commonv1.StatusResponse, error)
	StatusUpdate(ctx context.Context, req *commonv1.StatusUpdateRequest) (*commonv1.StatusResponse, error)
	Release(ctx context.Context, req *notificationv1.ReleaseRequest) (workerpool.JobResultPipe[*notificationv1.ReleaseResponse], error)
	Search(ctx context.Context, search *commonv1.SearchRequest, consumer func(ctx context.Context, batch []*notificationv1.Notification) error) error
	TemplateSave(ctx context.Context, req *notificationv1.TemplateSaveRequest) (*notificationv1.Template, error)
	TemplateSearch(ctx context.Context, search *notificationv1.TemplateSearchRequest, consumer func(ctx context.Context, batch []*notificationv1.Template) error) error
}

func NewNotificationBusiness(_ context.Context,
	workMan workerpool.Manager, eventsMan fevents.Manager,
	profileCli profilev1connect.ProfileServiceClient, tenancyCli tenancyv1connect.TenancyServiceClient,
	notificationRepo repository.NotificationRepository,
	notificationStatusRepo repository.NotificationStatusRepository,
	languageRepo repository.LanguageRepository,
	templateRepo repository.TemplateRepository,
	templateDataRepo repository.TemplateDataRepository,
	routeRepo repository.RouteRepository,
	opts ...Option,
) NotificationBusiness {
	nb := &notificationBusiness{
		workMan:                workMan,
		eventsMan:              eventsMan,
		profileCli:             profileCli,
		tenancyCli:             tenancyCli,
		notificationRepo:       notificationRepo,
		notificationStatusRepo: notificationStatusRepo,
		languageRepo:           languageRepo,
		templateRepo:           templateRepo,
		templateDataRepo:       templateDataRepo,
		routeRepo:              routeRepo,
		sensitiveTemplates:     map[string]struct{}{},
		priorityTemplates:      map[string]struct{}{},
		routingClaimTimeout:    events.DefaultRoutingClaimTimeout,
		rootTemplates:          repository.PlatformRootTemplates(),
		legacyTemplateLookups:  newLegacyTemplateLookupCounter(),
	}
	for _, opt := range opts {
		opt(nb)
	}
	return nb
}

// Option configures the notification business.
type Option func(*notificationBusiness)

// WithRoutingClaimTimeout sets how long a routing claim stands before Release may route a
// released but unrouted notification again (events.DefaultRoutingClaimTimeout by default).
func WithRoutingClaimTimeout(timeout time.Duration) Option {
	return func(nb *notificationBusiness) { nb.routingClaimTimeout = timeout }
}

// WithPriorityTemplates names the templates whose sends are latency critical. Their
// processing runs on the priority lane (events.WithPriorityLane).
func WithPriorityTemplates(names ...string) Option {
	return func(nb *notificationBusiness) {
		for _, name := range names {
			if name = strings.TrimSpace(name); name != "" {
				nb.priorityTemplates[name] = struct{}{}
			}
		}
	}
}

// usesPriorityLane reports whether a send skips the bulk queue: only an internal service
// (contact verification is sent by service-profile) sending an allow-listed template.
// Anyone else holding notification_send stays on the shared queue, so the lane cannot be
// used to jump a backlog.
func (nb *notificationBusiness) usesPriorityLane(ctx context.Context, template string) bool {
	if _, ok := nb.priorityTemplates[template]; !ok {
		return false
	}
	claims := security.ClaimsFromContext(ctx)
	return claims != nil && claims.IsInternalSystem()
}

// trustAttachments decides whether the caller may send attachments: only internal
// services and callers holding the service role in their partition may. A tenant user
// with notification_send could otherwise mail any calendar (organizer, alarms, links)
// under the partition's name, so their calendars are dropped here. The decision is
// stored with the notification for the integrations to enforce.
func (nb *notificationBusiness) trustAttachments(ctx context.Context, n *models.Notification) error {
	if _, ok := n.Payload[attachment.PayloadKeyICS]; !ok {
		return nil // nothing to trust; spares the role check
	}
	trusted, err := nb.callerIsService(ctx)
	if err != nil {
		return err
	}
	n.AttachmentsTrusted = trusted
	if !trusted {
		delete(n.Payload, attachment.PayloadKeyICS)
	}
	return nil
}

func (nb *notificationBusiness) callerIsService(ctx context.Context) (bool, error) {
	claims := security.ClaimsFromContext(ctx)
	if claims == nil {
		return false, nil
	}
	if claims.IsInternalSystem() {
		return true, nil
	}
	if nb.staff == nil {
		return false, nil
	}
	return nb.staff.IsService(ctx)
}

// rerouteReleased routes a released notification that was never routed (the routing
// emit was lost), through the same claim the save handler takes, so a routing still in
// flight (claim within its timeout) is not doubled. Inbound notifications are not
// sent anywhere, so they are never re-routed.
func (nb *notificationBusiness) rerouteReleased(ctx context.Context, logger *util.LogEntry, n *models.Notification) error {
	if !n.OutBound || routedBeforeMarkers(n) {
		return nil
	}
	claimed, err := nb.notificationRepo.ClaimRouting(ctx, n.GetID(), nb.routingClaimTimeout)
	if err != nil || !claimed {
		return err
	}
	if err = nb.eventsMan.Emit(nb.routingContext(ctx, n), events.NotificationOutRouteEvent, n.GetID()); err != nil {
		_ = nb.notificationRepo.UnclaimRouting(ctx, n.GetID())
		logger.WithError(err).WithField("notification_id", n.GetID()).Warn("could not re-emit notification out route")
		return err
	}
	logger.WithField("notification_id", n.GetID()).Info("re-routing released notification that was never dispatched")
	return nil
}

// routedBeforeMarkers reports whether n was routed by a version without the routing
// markers: never claimed, and it has a route or is ACTIVE/INACTIVE. The marker backfill only recognises
// such rows by a delivery status, so one whose last status was the release
// (ACTIVE/QUEUED) or that has none keeps routed_at empty. Release keeps the guard it
// had before the markers and leaves it alone.
func routedBeforeMarkers(n *models.Notification) bool {
	if n.RoutingClaimed || n.RoutedAt != nil {
		return false
	}
	state := commonv1.STATE(n.State)
	return n.RouteID != "" || state == commonv1.STATE_ACTIVE || state == commonv1.STATE_INACTIVE
}

// routingContext puts the routing of n on the priority lane when the caller is an
// internal service and n uses a priority template, as QueueOut does.
func (nb *notificationBusiness) routingContext(ctx context.Context, n *models.Notification) context.Context {
	if nb.usesPriorityLane(ctx, nb.templateName(ctx, n.TemplateID)) {
		return events.WithPriorityLane(ctx)
	}
	return ctx
}

// templateName returns the name of the template with the given id, or "" when there is
// none or it cannot be read.
func (nb *notificationBusiness) templateName(ctx context.Context, templateID string) string {
	if templateID == "" || len(nb.priorityTemplates) == 0 {
		return ""
	}
	t, err := nb.templateRepo.GetByID(ctx, templateID)
	if err != nil || t == nil {
		return ""
	}
	return t.Name
}

type notificationBusiness struct {
	// inboundProviders are the provider integrations' service accounts (WithOptOuts).
	inboundProviders       map[string]struct{}
	routingClaimTimeout    time.Duration
	staff                  staffChecker
	sensitiveTemplates     map[string]struct{}
	priorityTemplates      map[string]struct{}
	eventsMan              fevents.Manager
	workMan                workerpool.Manager
	profileCli             profilev1connect.ProfileServiceClient
	tenancyCli             tenancyv1connect.TenancyServiceClient
	notificationRepo       repository.NotificationRepository
	notificationStatusRepo repository.NotificationStatusRepository
	languageRepo           repository.LanguageRepository
	templateRepo           repository.TemplateRepository
	templateDataRepo       repository.TemplateDataRepository
	routeRepo              repository.RouteRepository
	// rootTemplates is the tenancy whose templates every partition falls back to.
	rootTemplates repository.TemplateOwner
	// legacyTemplateLookups counts sends that needed the legacy template lookup.
	legacyTemplateLookups telemetry.Counter
	// optOuts records inbound STOP/START keywords; nil disables recording.
	optOuts repository.OptOutRepository
}

func (nb *notificationBusiness) QueueOut(ctx context.Context, message *notificationv1.Notification) (*commonv1.StatusResponse, error) {
	logger := util.Log(ctx)

	logger.Debug("handling queue out request")

	n := models.NotificationFromAPI(ctx, message)
	n.OutBound = true
	if err := nb.trustAttachments(ctx, n); err != nil {
		logger.WithError(err).Warn("could not check whether the caller may send attachments")
		return nil, err
	}
	if message.AutoRelease {
		releaseDate := time.Now()
		n.ReleasedAt = &releaseDate
	}

	language, err := nb.languageRepo.GetOrCreateByCode(ctx, message.GetLanguage())

	if err != nil {
		logger.WithError(err).Warn("could not get language")
		return nil, err
	}

	n.LanguageID = language.GetID()

	templateID := ""
	if message.GetTemplate() != "" {
		t, err0 := nb.resolveTemplate(ctx, message.GetTemplate())
		if err0 != nil {
			logger.WithError(err0).Warn("could not get template")
			return nil, err0
		}

		templateID = t.GetID()
	}

	n.TemplateID = templateID

	if nb.usesPriorityLane(ctx, message.GetTemplate()) {
		ctx = events.WithPriorityLane(ctx)
		// A latency-critical template sent by an internal service (the sign-in code)
		// reaches a contact even on a channel they opted out of: STOP must not lock
		// anyone out of their account.
		n.OptOutExempt = true
	}

	if err = n.ValidateFieldLengths(); err != nil {
		return nil, withCause(connect.CodeInvalidArgument, err)
	}

	// The save handler writes the notification together with its initial status.
	err = nb.eventsMan.Emit(ctx, events.NotificationSaveEvent, n)
	if err != nil {
		logger.WithError(err).Warn("could not emit event save")
		return nil, err
	}

	return models.NewInitialStatus(n).ToAPI(), nil
}

func (nb *notificationBusiness) QueueIn(ctx context.Context, message *notificationv1.Notification) (*commonv1.StatusResponse, error) {
	logger := util.Log(ctx)

	logger.Debug("handling queue in request")

	n := models.NotificationFromAPI(ctx, message)
	n.OutBound = false
	releaseDate := time.Now()
	n.ReleasedAt = &releaseDate

	language, err := nb.languageRepo.GetOrCreateByCode(ctx, message.GetLanguage())

	if err != nil {
		logger.WithError(err).Warn("could not get language")
		return nil, err
	}

	n.LanguageID = language.GetID()

	if err = n.ValidateFieldLengths(); err != nil {
		return nil, withCause(connect.CodeInvalidArgument, err)
	}

	// Recorded before the save, so a failure is returned and the provider redelivers.
	if err = nb.applyOptOutKeyword(ctx, n); err != nil {
		logger.WithError(err).Warn("could not apply opt-out keyword")
		return nil, err
	}

	// The save handler writes the notification together with its initial status.
	err = nb.eventsMan.Emit(ctx, events.NotificationSaveEvent, n)
	if err != nil {
		logger.WithError(err).Warn("could not emit notification")
		return nil, err
	}

	return models.NewInitialStatus(n).ToAPI(), nil
}

func (nb *notificationBusiness) Status(ctx context.Context, statusReq *commonv1.StatusRequest) (*commonv1.StatusResponse, error) {
	logger := util.Log(ctx).WithField("notification_id", statusReq.GetId())
	logger.Debug("handling status check request")

	ctx, err := partitionScoped(ctx)
	if err != nil {
		return nil, err
	}

	n, err := nb.notificationRepo.GetByID(ctx, statusReq.GetId())
	if err != nil {
		logger.WithError(err).Warn("could not get by id")
		return nil, err
	}
	reader, err := nb.scopeReader(ctx)
	if err != nil {
		return nil, err
	}
	if !reader.visible(n) {
		return nil, connect.NewError(connect.CodeNotFound, "notification not found")
	}

	nStatus, err := nb.notificationStatusRepo.GetByID(ctx, n.StatusID)
	if err != nil {
		logger.WithError(err).Warn("unable to get by status id")
		return nil, err
	}
	return nStatus.ToAPI(), nil
}

func (nb *notificationBusiness) StatusUpdate(ctx context.Context, statusReq *commonv1.StatusUpdateRequest) (*commonv1.StatusResponse, error) {
	logger := util.Log(ctx).WithFields(map[string]any{
		"notification_id": statusReq.GetId(),
		"external_id":     statusReq.GetExternalId(),
	})
	logger.Debug("handling status update request")

	ctx, err := statusUpdateScoped(ctx, statusReq.GetId())
	if err != nil {
		return nil, err
	}

	n, err := nb.resolveNotification(ctx, statusReq.GetId(), statusReq.GetExternalId())
	if err != nil {
		logger.WithError(err).Warn("could not resolve notification for status update")
		return nil, err
	}

	// A report on a priority send keeps the lane: its status save, and any fallback send
	// that save schedules, are part of delivering the code.
	if nb.usesPriorityLane(ctx, nb.templateName(ctx, n.TemplateID)) {
		ctx = events.WithPriorityLane(ctx)
	}

	nStatus := models.NotificationStatus{
		NotificationID: n.GetID(),
		State:          int32(reportedState(statusReq.GetState(), statusReq.GetStatus())),
		Status:         int32(statusReq.GetStatus()),
		ExternalID:     statusReq.GetExternalId(),
		Extra:          statusReq.GetExtras().AsMap(),
	}

	nStatus.GenID(ctx)

	// Queue out notification status for further processing
	err = nb.eventsMan.Emit(ctx, events.NotificationStatusSaveEvent, nStatus)
	if err != nil {
		logger.WithError(err).Warn("could not save status")
		return nil, err
	}

	return nStatus.ToAPI(), nil
}

// reportedState is the state recorded for a status report. Reports arrive after the
// notification was routed, so a client's state never moves it back before ACTIVE (the
// proto default, CREATED, is what a report without a state carries), and a failure
// is always INACTIVE.
func reportedState(state commonv1.STATE, status commonv1.STATUS) commonv1.STATE {
	if status == commonv1.STATUS_FAILED {
		return commonv1.STATE_INACTIVE
	}
	if state < commonv1.STATE_ACTIVE {
		return commonv1.STATE_ACTIVE
	}
	return state
}

// resolveNotification loads a notification by id, or by the provider-assigned external id
// when no id is given (delivery reports only know the provider's message id).
func (nb *notificationBusiness) resolveNotification(ctx context.Context, id, externalID string) (*models.Notification, error) {
	if id != "" {
		return nb.notificationRepo.GetByID(ctx, id)
	}
	if externalID != "" {
		return nb.notificationRepo.GetByExternalID(ctx, externalID)
	}
	return nil, connect.NewError(connect.CodeInvalidArgument, "notification id or external id is required")
}

func (nb *notificationBusiness) Release(ctx context.Context, releaseReq *notificationv1.ReleaseRequest) (workerpool.JobResultPipe[*notificationv1.ReleaseResponse], error) {

	ctx, scopeErr := partitionScoped(ctx)
	if scopeErr != nil {
		return nil, scopeErr
	}

	job := workerpool.NewJob(func(ctx context.Context, resultPipe workerpool.JobResultPipe[*notificationv1.ReleaseResponse]) error {

		logger := util.Log(ctx)
		logger.Debug("handling release request")

		notificationList, err := nb.notificationRepo.GetByIDList(ctx, releaseReq.GetId()...)
		if err != nil {
			logger.WithError(err).Warn("could not fetch by id")
			return err
		}

		var releasedStatusIDs []string
		var alreadyReleased, notificationsToUpdate []*models.Notification

		releaseDate := time.Now()

		for _, n := range notificationList {

			if n.IsReleased() {
				alreadyReleased = append(alreadyReleased, n)
				if n.StatusID != "" {
					releasedStatusIDs = append(releasedStatusIDs, n.StatusID)
				}

				if err = nb.rerouteReleased(ctx, logger, n); err != nil {
					return err
				}
			} else {
				n.ReleasedAt = &releaseDate
				notificationsToUpdate = append(notificationsToUpdate, n)
			}

		}

		var statusesToRelease []*commonv1.StatusResponse
		for _, n := range notificationsToUpdate {

			// Persist the release and claim routing in one conditional update: only the
			// caller that releases it routes it, and a redelivered save finds it claimed.
			released, releaseErr := nb.notificationRepo.ReleaseAndClaim(ctx, n.GetID(), releaseDate)
			if releaseErr != nil {
				logger.WithError(releaseErr).WithField("notification_id", n.GetID()).Warn("could not persist release")
				return releaseErr
			}
			if !released {
				// A concurrent Release won; it routes the notification.
				continue
			}

			err = nb.eventsMan.Emit(nb.routingContext(ctx, n), events.NotificationOutRouteEvent, n.GetID())
			if err != nil {
				// Give the claim back so a retried Release (or the sweeper) can route it now
				// rather than after the claim timeout; it stays released.
				if unclaimErr := nb.notificationRepo.UnclaimRouting(ctx, n.GetID()); unclaimErr != nil {
					logger.WithError(unclaimErr).WithField("notification_id", n.GetID()).Warn("could not give back the routing claim")
				}
				logger.WithError(err).WithField("notification_id", n.GetID()).Warn("could not emit notification out route")
				return err
			}

			nStatus := models.NotificationStatus{
				NotificationID: n.GetID(),
				State:          int32(commonv1.STATE_ACTIVE.Number()),
				Status:         int32(commonv1.STATUS_QUEUED.Number()),
			}

			nStatus.GenID(ctx)

			// Release notification status save for further processing
			err = nb.eventsMan.Emit(ctx, events.NotificationStatusSaveEvent, nStatus)
			if err != nil {
				logger.WithError(err).Warn("could not emit notification status")
				return err
			}

			statusesToRelease = append(statusesToRelease, nStatus.ToAPI())
		}

		if len(statusesToRelease) > 0 {
			err = resultPipe.WriteResult(ctx, &notificationv1.ReleaseResponse{Data: statusesToRelease})
			if err != nil {
				return err
			}
		}

		statusesToRelease = nil
		if len(releasedStatusIDs) > 0 {
			notificationStatusList, listErr := nb.notificationStatusRepo.GetByIDList(ctx, releasedStatusIDs...)
			if listErr != nil {
				logger.WithError(listErr).Warn("could not get notification status")
				return listErr
			}

			for _, nStatus := range notificationStatusList {
				statusesToRelease = append(statusesToRelease, nStatus.ToAPI())
			}
		}

		// Already-released notifications whose status row has not landed yet still get a
		// response, so callers see one entry per requested id.
		for _, n := range alreadyReleased {
			if n.StatusID == "" {
				statusesToRelease = append(statusesToRelease, &commonv1.StatusResponse{
					Id: n.GetID(), State: commonv1.STATE(n.State), Status: commonv1.STATUS_QUEUED, ExternalId: n.ExternalID,
				})
			}
		}

		if len(statusesToRelease) > 0 {
			err = resultPipe.WriteResult(ctx, &notificationv1.ReleaseResponse{Data: statusesToRelease})
			if err != nil {
				return err
			}
		}

		return nil
	})

	err := workerpool.SubmitJob(ctx, nb.workMan, job)
	if err != nil {
		return nil, err
	}

	return job, nil
}

func (nb *notificationBusiness) convertNotificationsToAPI(
	ctx context.Context,
	notificationList []*models.Notification,
) ([]*notificationv1.Notification, error) {
	var responsesList []*notificationv1.Notification

	var statusIDList []string
	languageIDMap := map[string]struct{}{}

	for _, p := range notificationList {
		if p.StatusID != "" {
			statusIDList = append(statusIDList, p.StatusID)
		}
		if p.LanguageID != "" {
			languageIDMap[p.LanguageID] = struct{}{}
		}
	}

	languageIDList := make([]string, 0, len(languageIDMap))
	for key := range languageIDMap {
		languageIDList = append(languageIDList, key)
	}

	languageList, err := nb.languageRepo.GetByIDList(ctx, languageIDList...)
	if err != nil {
		return nil, err
	}

	languageMap := make(map[string]*models.Language)
	for _, language := range languageList {
		languageMap[language.ID] = language
	}

	statusList, err := nb.notificationStatusRepo.GetByIDList(ctx, statusIDList...)
	if err != nil {
		return nil, err
	}

	statusMap := make(map[string]*models.NotificationStatus)
	for _, status := range statusList {
		statusMap[status.ID] = status
	}

	for _, not := range notificationList {
		status := statusMap[not.StatusID]
		language := languageMap[not.LanguageID]

		// Convert the payment model to the API response format
		result := not.ToAPI(status, language, nil)
		responsesList = append(responsesList, result)
	}

	return responsesList, nil
}

func (nb *notificationBusiness) Search(ctx context.Context, searchQuery *commonv1.SearchRequest, consumer func(ctx context.Context, batch []*notificationv1.Notification) error) error {

	logger := util.Log(ctx)

	logger.Debug("handling search request")

	ctx, err := partitionScoped(ctx)
	if err != nil {
		return err
	}

	// Extract pagination from cursor
	var searchOpts []data.SearchOption

	cursor := searchQuery.GetCursor()

	if cursor != nil {

		offset, offsetErr := strconv.Atoi(cursor.GetPage())
		if offsetErr != nil {
			offset = 0
		}

		searchOpts = append(searchOpts, data.WithSearchOffset(offset), data.WithSearchLimit(int(cursor.GetLimit())))
	}

	andFilters, orFilters, err := notificationSearchFilters(searchQuery)
	if err != nil {
		return err
	}
	reader, err := nb.scopeReader(ctx)
	if err != nil {
		return err
	}
	if reader.recipientOnly {
		// Overrides any recipient filter the caller sent.
		andFilters["recipient_profile_id = ?"] = reader.profileID
	}
	sensitive, err := nb.sensitiveTemplateIDs(ctx)
	if err != nil {
		return err
	}
	if clause, ids, ok := reader.sensitiveFilter(sensitive, andFilters, orFilters); ok {
		andFilters[clause] = ids
	}
	if len(andFilters) > 0 {
		searchOpts = append(searchOpts, data.WithSearchFiltersAndByValue(andFilters))
	}
	if len(orFilters) > 0 {
		searchOpts = append(searchOpts, data.WithSearchFiltersOrByValue(orFilters))
	}

	query := data.NewSearchQuery(searchOpts...)
	results, err := nb.notificationRepo.Search(ctx, query)
	if err != nil {
		logger.WithError(err).Warn("failed to search notifications")
		return err
	}

	return workerpool.ConsumeResultStream(ctx, results, func(res []*models.Notification) error {
		for _, n := range res {
			reader.redact(n, sensitive)
		}
		finalRes, convErr := nb.convertNotificationsToAPI(ctx, res)
		if convErr != nil {
			return convErr
		}

		consumeErr := consumer(ctx, finalRes)
		if consumeErr != nil {
			return consumeErr
		}
		return nil
	})

}

func (nb *notificationBusiness) convertTemplatesToAPI(ctx context.Context, language *models.Language, templateList []*models.Template) ([]*notificationv1.Template, error) {
	var responsesList []*notificationv1.Template

	var templateIDList []string

	for _, p := range templateList {
		templateIDList = append(templateIDList, p.GetID())
	}

	var err error
	var templateDataList []*models.TemplateData

	if language != nil {

		// By code: a root template's bodies are stored against the root partition's
		// language rows, not the caller's.
		templateDataList, err = nb.templateDataRepo.GetByTemplateIDAndLanguageCode(ctx, language.Code, templateIDList...)
		if err != nil {
			return nil, err
		}
	} else {
		templateDataList, err = nb.templateDataRepo.GetByTemplateID(ctx, templateIDList...)
		if err != nil {
			return nil, err
		}
	}

	languageIDMap := map[string]struct{}{}

	for _, tData := range templateDataList {
		languageIDMap[tData.LanguageID] = struct{}{}
	}

	languageIDList := make([]string, 0, len(languageIDMap))
	for key := range languageIDMap {
		languageIDList = append(languageIDList, key)
	}

	languageList, err := nb.languageRepo.GetByIDList(ctx, languageIDList...)
	if err != nil {
		return nil, err
	}

	languageMap := make(map[string]*models.Language)
	for _, l := range languageList {
		languageMap[l.ID] = l
	}

	apiTDataMap := map[string][]*notificationv1.TemplateData{}

	for _, tmplData := range templateDataList {

		lang := languageMap[tmplData.LanguageID]
		apiTDataMap[tmplData.TemplateID] = append(apiTDataMap[tmplData.TemplateID], tmplData.ToApi(lang.ToApi()))
	}

	for _, tmpl := range templateList {
		tDataList := apiTDataMap[tmpl.ID]
		result := tmpl.ToApi(tDataList)
		responsesList = append(responsesList, result)
	}

	return responsesList, nil
}

func (nb *notificationBusiness) TemplateSearch(ctx context.Context, searchQuery *notificationv1.TemplateSearchRequest, consumer func(ctx context.Context, batch []*notificationv1.Template) error) error {

	logger := util.Log(ctx)

	logger.Debug("handling template search request")

	searchOpts := []data.SearchOption{
		data.WithSearchLimit(int(searchQuery.GetCount())),
		data.WithSearchOffset(int(searchQuery.GetPage())),
	}

	if searchQuery.GetQuery() != "" {
		searchOpts = append(
			searchOpts,
			data.WithSearchFiltersOrByValue(
				map[string]any{"searchable @@ websearch_to_tsquery( 'english', ?) ": searchQuery.GetQuery()},
			),
		)
	}

	var err error
	var language *models.Language
	if searchQuery.GetLanguageCode() != "" {
		language, err = nb.languageRepo.GetOrCreateByCode(ctx, searchQuery.GetLanguageCode())

		if err != nil {
			return err
		}
	}

	// A caller in a partition sees its partition's templates and the root partition's
	// shared ones it does not override. Both are named explicitly, so the reads run
	// under the system scope instead of the caller's row-level security, which would
	// hide the root rows.
	readCtx := ctx
	if owner, ok := callerTemplateOwner(ctx); ok {
		searchOpts = append(searchOpts, data.WithSearchClauses(repository.TemplatesVisibleTo(owner, nb.rootTemplates)))
		readCtx = repository.SystemScope(ctx, "template search")
	}

	query := data.NewSearchQuery(searchOpts...)

	templateList, err := nb.templateRepo.Search(readCtx, query)
	if err != nil {
		return err
	}

	for {
		res, ok := templateList.ReadResult(ctx)
		if !ok {
			return nil
		}

		if res.IsError() {
			return res.Error()
		}

		finalRes, convErr := nb.convertTemplatesToAPI(readCtx, language, res.Item())
		if convErr != nil {
			return convErr
		}

		writeErr := consumer(ctx, finalRes)
		if writeErr != nil {
			return writeErr
		}
	}
}

// templateSubjectKey is the reserved key in TemplateSaveRequest.data carrying the
// message subject (used by email integrations). It is not a channel type.
const templateSubjectKey = "subject"

// templateDataTypeMaxLen mirrors the varchar(10) width of template_data.type.
const templateDataTypeMaxLen = 10

// parseTemplateSaveData splits the request data map into channel bodies and the optional subject,
// validating that every value is a string.
func parseTemplateSaveData(input map[string]any) (channels map[string]string, subject string, err error) {
	channels = make(map[string]string, len(input))
	for key, val := range input {
		str, ok := val.(string)
		if !ok {
			return nil, "", connect.Errorf(connect.CodeInvalidArgument,
				"template data value for %q must be a string, got %T", key, val)
		}

		if key == templateSubjectKey {
			subject = str
			continue
		}

		if key == "" || len(key) > templateDataTypeMaxLen {
			return nil, "", connect.Errorf(connect.CodeInvalidArgument,
				"template data key %q must be a channel type of 1-%d characters", key, templateDataTypeMaxLen)
		}

		channels[key] = str
	}
	return channels, subject, nil
}

// checkTemplateBodies rejects an html body that html/template cannot parse or
// escape, since it would fail at every send. Other bodies are plain text.
func checkTemplateBodies(name, languageCode string, channels map[string]string) error {
	body, ok := channels[models.MessageBodyHTMLKey]
	if !ok {
		return nil
	}
	if err := templating.CheckHTML(body); err != nil {
		return connect.Errorf(connect.CodeInvalidArgument,
			"template %q language %q: %s body cannot be rendered as HTML: %v",
			name, languageCode, models.MessageBodyHTMLKey, err)
	}
	return nil
}

// upsertTemplate returns the template with the given name in the caller's partition,
// creating it there if absent; it never reads or changes another partition's template
// (the root partition's included) of the same name. When it already exists, extra is
// merged over the stored extra map. The returned bool is true if the row was created.
// An unauthenticated context (security disabled) keeps the previous lookup.
func (nb *notificationBusiness) upsertTemplate(ctx context.Context, name string, extra map[string]any) (*models.Template, bool, error) {
	owner, hasOwner := callerTemplateOwner(ctx)
	if !hasOwner && security.ClaimsFromContext(ctx) != nil {
		return nil, false, errNoPartitionScope()
	}

	var template *models.Template
	var err error
	if hasOwner {
		template, err = nb.templateRepo.GetByNameIn(ctx, name, owner)
	} else {
		template, err = nb.templateRepo.GetByName(ctx, name)
	}
	if err != nil {
		if !data.ErrorIsNoRows(err) {
			return nil, false, err
		}

		template = &models.Template{Name: name, Extra: extra}
		template.TenantID = owner.TenantID
		template.PartitionID = owner.PartitionID
		if err = nb.templateRepo.Create(ctx, template); err != nil {
			return nil, false, err
		}
		return template, true, nil
	}

	if len(extra) == 0 {
		return template, false, nil
	}

	if template.Extra == nil {
		template.Extra = data.JSONMap{}
	}
	for k, v := range extra {
		template.Extra[k] = v
	}

	rows, err := nb.templateRepo.Update(ctx, template, "extra")
	if err != nil {
		return nil, false, err
	}
	if rows == 0 {
		return nil, false, connect.Errorf(connect.CodeAborted,
			"template %s was modified concurrently, retry", name)
	}
	return template, false, nil
}

// upsertTemplateData writes the body (and subject) for one (template, language, channel
// type). New rows belong to the template's tenancy.
func (nb *notificationBusiness) upsertTemplateData(ctx context.Context, template *models.Template, languageID, dataType, detail, subject string) error {
	templateID := template.GetID()
	templateData, err := nb.templateDataRepo.GetByTemplateLanguageAndType(ctx, templateID, languageID, dataType)
	if err != nil {
		if !data.ErrorIsNoRows(err) {
			return err
		}

		row := &models.TemplateData{
			TemplateID: templateID,
			LanguageID: languageID,
			Type:       dataType,
			Detail:     detail,
			Subject:    subject,
		}
		row.TenantID = template.TenantID
		row.PartitionID = template.PartitionID
		return nb.templateDataRepo.Create(ctx, row)
	}

	templateData.Detail = detail
	templateData.Subject = subject

	rows, err := nb.templateDataRepo.Update(ctx, templateData, "detail", "subject")
	if err != nil {
		return err
	}
	if rows == 0 {
		return connect.Errorf(connect.CodeAborted,
			"template data %s/%s was modified concurrently, retry", templateID, dataType)
	}
	return nil
}

// TemplateSave registers a template by name. It is idempotent: repeated calls with the same name
// update the existing template's extra map and the per-channel bodies for the given language instead
// of creating duplicates, so consumer services can call it on every deploy.
func (nb *notificationBusiness) TemplateSave(ctx context.Context, req *notificationv1.TemplateSaveRequest) (*notificationv1.Template, error) {
	logger := util.Log(ctx).WithField("template_name", req.GetName())

	logger.Debug("handling template save request")

	if req.GetName() == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "template name is required")
	}

	channels, subject, err := parseTemplateSaveData(req.GetData().AsMap())
	if err != nil {
		return nil, err
	}

	// Validate before any write so a rejected request stores nothing.
	if err = checkTemplateBodies(req.GetName(), req.GetLanguageCode(), channels); err != nil {
		return nil, err
	}

	language, err := nb.languageRepo.GetOrCreateByCode(ctx, req.GetLanguageCode())
	if err != nil {
		logger.WithError(err).Debug("language for template is required")
		return nil, err
	}

	template, created, err := nb.upsertTemplate(ctx, req.GetName(), req.GetExtra().AsMap())
	if err != nil {
		return nil, err
	}

	for dataType, detail := range channels {
		err = nb.upsertTemplateData(ctx, template, language.GetID(), dataType, detail, subject)
		if err != nil {
			return nil, err
		}
	}

	logger.WithField("template_id", template.GetID()).
		WithField("language_code", language.Code).
		WithField("created", created).
		WithField("channels", len(channels)).
		Info("template saved")

	template, err = nb.templateRepo.GetByID(ctx, template.GetID())
	if err != nil {
		logger.WithError(err).Debug("could not get existing template")
		return nil, err
	}

	languageMap := map[string]*models.Language{}

	var apiTemplateDataList []*notificationv1.TemplateData

	templateDataList, err := nb.templateDataRepo.GetByTemplateID(ctx, template.GetID())
	if err != nil {
		logger.WithError(err).Debug("could not get existing template tData")
		return nil, err
	}
	for _, tData := range templateDataList {

		lang, ok := languageMap[tData.LanguageID]
		if !ok {
			lang, err = nb.languageRepo.GetByID(ctx, tData.LanguageID)
			if err != nil {
				return nil, err
			}
			languageMap[tData.LanguageID] = lang
		}

		apiTemplateDataList = append(apiTemplateDataList, tData.ToApi(lang.ToApi()))
	}

	return template.ToApi(apiTemplateDataList), nil
}
