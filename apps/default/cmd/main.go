package main

import (
	"context"
	_ "embed"
	"net/http"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationpb "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	"buf.build/gen/go/antinvestor/tenancy/connectrpc/go/v2/tenancy/v1/tenancyv1connect"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	apis "github.com/antinvestor/common/v3"
	"github.com/antinvestor/common/v3/connection"
	"github.com/antinvestor/common/v3/permissions"
	"github.com/antinvestor/common/v3/servicecatalog"
	aconfig "github.com/antinvestor/service-notification/apps/default/config"
	"github.com/antinvestor/service-notification/apps/default/service/authz"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	events2 "github.com/antinvestor/service-notification/apps/default/service/events"
	"github.com/antinvestor/service-notification/apps/default/service/handlers"
	"github.com/antinvestor/service-notification/apps/default/service/layouts"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/pkg/trustage"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/security/authorizer"
	connectInterceptors "github.com/pitabwire/frame/v3/security/interceptors/connect"
	"github.com/pitabwire/frame/v3/security/interceptors/httptor"
	"github.com/pitabwire/frame/v3/setup"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/frame/v3/workerpool"
	"github.com/pitabwire/util"
)

// maxRequestMessageBytes caps each received Connect message.
const maxRequestMessageBytes = 16 << 20

//go:embed spec/notification.openapi.yaml
var notificationAPISpecFile []byte

func main() {
	tmpCtx := context.Background()

	// Migration/setup jobs must not require OIDC or peer service clients.
	cfg, err := config.FromEnv[aconfig.NotificationConfig]()
	if err != nil {
		util.Log(tmpCtx).WithError(err).Fatal("could not process configs")
		return
	}

	if cfg.Name() == "" {
		cfg.ServiceName = "service_notification"
	}
	if err = cfg.ValidateRetention(); err != nil {
		util.Log(tmpCtx).WithError(err).Fatal("invalid retention configuration")
		return
	}

	// Create service
	ctx, svc := frame.NewServiceWithContext(
		tmpCtx,
		frame.WithConfig(&cfg),
		// The sweeper, template recognition and the routing marker backfill act on every
		// partition through this system principal (repository.SystemScope).
		frame.WithSystemPrincipalAllowGlobal(repository.SystemPrincipalService),
		frame.WithDatastore(),
	)

	svc.Setup().RegisterFunc(setup.NameMigrate, func(ctx context.Context) error {
		return repository.Migrate(ctx, svc.DatastoreManager(), cfg.GetDatabaseMigrationPath())
	})
	// Advisory: log stored html template bodies html/template cannot render. Never fails.
	svc.Setup().RegisterFunc(setup.NameVerify, func(ctx context.Context) error {
		dbPool, dbErr := requireDatastore(ctx, svc)
		if dbErr != nil {
			util.Log(ctx).WithError(dbErr).Warn("skipping stored html template check")
			return nil
		}
		business.ReportStoredHTMLTemplates(ctx, repository.NewTemplateDataRepository(ctx, dbPool, svc.WorkManager()))
		return nil
	})
	// Retention of ephemeral routes runs only when trustage fires its schedule, so a
	// secure deploy that cannot register it fails rather than keep chat traffic forever.
	// It runs after the permission manifest: a trustage outage must not stop permissions
	// being published (RunAfter holds whatever the order steps are registered or named in).
	svc.Setup().RegisterFunc(trustage.StepName, func(ctx context.Context) error {
		return trustage.SyncWorkflows(ctx, &cfg, "service-notification", cfg.IsRunSecurely())
	})
	svc.Setup().RunAfter(trustage.StepName, setup.NamePermissions)
	defer svc.Stop(ctx)
	log := util.Log(ctx)

	// Register permission manifest for the notification service namespace.
	notificationSD := notificationpb.File_notification_v1_notification_proto.Services().ByName("NotificationService")

	if frame.ShouldRunSetup(&cfg) {
		svc.Init(ctx, frame.WithPermissionRegistration(notificationSD))
		if setupErr := svc.RunSetupForProcess(ctx, &cfg); setupErr != nil {
			log.WithError(setupErr).Fatal("setup plan failed")
		}
		log.Info("setup plan complete — exiting")
		return
	}

	if err = cfg.LoadOauth2Config(ctx); err != nil {
		log.WithError(err).Fatal("could not load oauth2/oidc config")
		return
	}

	sm := svc.SecurityManager()
	workMan := svc.WorkManager()
	qMan := svc.QueueManager()
	// Latency-critical sends (PRIORITY_TEMPLATES) get a queue and consumer of their own.
	lanes := events2.NewLaneManager(svc.EventsManager(), qMan, cfg.EventsPriorityQueueURL)
	if !lanes.PriorityEnabled() {
		log.Warn("EVENTS_PRIORITY_QUEUE_URL is not set: priority sends share the events queue with bulk sends")
	}
	evtsMan := lanes

	// Setup clients (runtime only)
	profileCli, err := setupProfileClient(ctx, cfg)
	if err != nil {
		log.WithError(err).Fatal("main -- Could not setup profile client")
	}

	tenancyCli, err := setupTenancyClient(ctx, cfg)
	if err != nil {
		log.WithError(err).Fatal("main -- Could not setup partition client")
	}

	dbPool, err := requireDatastore(ctx, svc)
	if err != nil {
		log.WithError(err).Fatal("could not start without a database")
	}

	// Initialise repositories
	notificationRepo := repository.NewNotificationRepository(ctx, dbPool, workMan)
	notificationStatusRepo := repository.NewNotificationStatusRepository(ctx, dbPool, workMan)
	languageRepo := repository.NewLanguageRepository(ctx, dbPool, workMan)
	templateRepo := repository.NewTemplateRepository(ctx, dbPool, workMan)
	templateDataRepo := repository.NewTemplateDataRepository(ctx, dbPool, workMan)
	routeRepo := repository.NewRouteRepository(ctx, dbPool, workMan)
	optOutRepo := repository.NewOptOutRepository(ctx, dbPool, workMan)
	layoutRepo := repository.NewLayoutRepository(ctx, dbPool, workMan)

	// Email layouts: resolved per partition (own, then ancestors in the tenant, then the
	// platform layout) and cached; a change drops the tenant's cached layouts.
	layoutResolver := layouts.NewResolver(layoutRepo, tenancyCli,
		layouts.WithDefaultLayout(cfg.EmailLayoutDefaultEnabled),
		layouts.WithCacheTTL(cfg.EmailLayoutCacheTTL))
	layoutBusiness := business.NewLayoutBusiness(layoutRepo, layoutResolver)

	// Create business logic with all dependencies
	notificationBusiness := business.NewNotificationBusiness(ctx, workMan, evtsMan, profileCli, tenancyCli,
		notificationRepo, notificationStatusRepo, languageRepo, templateRepo, templateDataRepo, routeRepo,
		business.WithStaffChecker(authz.NewStaffChecker(sm.GetAuthorizer(ctx))),
		business.WithSensitiveTemplates(cfg.SensitiveTemplates...),
		business.WithPriorityTemplates(cfg.PriorityTemplates...),
		business.WithOptOuts(optOutRepo, cfg.InboundProviderServices...),
		business.WithRootTemplatePartition(cfg.RootTemplateTenantID, cfg.RootTemplatePartitionID),
		business.WithRoutingClaimTimeout(cfg.RoutingClaimTimeout))

	// Setup Connect server
	retention := business.NewRetention(repository.NewRetentionRepository(dbPool),
		business.WithRetentionAge(cfg.RetentionAge), business.WithRetentionBatch(cfg.RetentionBatch))
	connectHandler := setupConnectServer(ctx, sm, workMan, notificationBusiness, layoutBusiness, retention, cfg.RetentionCallers)

	// Runtime only — permission manifests publish on the setup Job path above.
	if timingErr := events2.ValidateRoutingTiming(cfg.RoutingClaimTimeout, cfg.RoutingSweepMaxAge); timingErr != nil {
		log.WithError(timingErr).Fatal("invalid routing configuration")
	}

	// Routes released notifications whose routing claim lapsed (a pod died between the
	// claim and the routing emit). Every replica sweeps; the claim routes each one once.
	sweeper := events2.NewRoutingSweeper(evtsMan, notificationRepo, cfg.RoutingClaimTimeout,
		events2.WithSweepMaxAge(cfg.RoutingSweepMaxAge),
		events2.WithSweepPriorityTemplates(func(ctx context.Context) (map[string]struct{}, error) {
			ids, idErr := templateRepo.IDsByName(ctx, cfg.PriorityTemplates...)
			set := make(map[string]struct{}, len(ids))
			for _, id := range ids {
				set[id] = struct{}{}
			}
			return set, idErr
		}))

	serviceOptions := append(lanes.Options(),
		frame.WithBackgroundConsumer(func(ctx context.Context) error {
			return sweeper.Run(ctx, events2.DefaultRoutingSweepInterval)
		}),
		frame.WithHTTPHandler(connectHandler),
		frame.WithRegisterEvents(
			events2.NewNotificationSave(ctx, evtsMan, notificationRepo, notificationStatusRepo,
				events2.WithRoutingLease(cfg.RoutingClaimTimeout)),
			events2.NewNotificationStatusSave(ctx, evtsMan, notificationRepo, notificationStatusRepo).
				WithFallbackRoutes(routeRepo, cfg.PriorityRoutePartitionID).
				WithFallbackContacts(profileCli, optOutRepo),
			events2.NewNotificationInRoute(ctx, qMan, evtsMan, notificationRepo, routeRepo),
			events2.NewNotificationInQueue(ctx, qMan, evtsMan, notificationRepo, languageRepo, routeRepo, profileCli, notificationStatusRepo),
			events2.NewNotificationOutRoute(ctx, evtsMan, profileCli, notificationRepo, routeRepo, optOutRepo).
				WithPriorityRoutePartition(cfg.PriorityRoutePartitionID),
			events2.NewNotificationOutQueue(ctx, qMan, evtsMan, profileCli, tenancyCli,
				notificationRepo, notificationStatusRepo, languageRepo, templateRepo, templateDataRepo, routeRepo,
				events2.WithOutQueueRootTemplates(cfg.RootTemplateTenantID, cfg.RootTemplatePartitionID),
				events2.WithOutQueueLayouts(layoutResolver))),
	)

	svc.Init(ctx, serviceOptions...)

	// Start the service
	err = svc.Run(ctx, "")
	if err != nil {
		log.WithError(err).Fatal("could not run Server")
	}
}

// setupProfileClient creates and configures the profile client.
func setupProfileClient(
	ctx context.Context,
	cfg aconfig.NotificationConfig) (profilev1connect.ProfileServiceClient, error) {
	return connection.NewServiceClient(ctx, &cfg, apis.ServiceTarget{
		Endpoint:              cfg.ProfileServiceURI,
		WorkloadAPITargetPath: cfg.ProfileServiceWorkloadAPITargetPath,
		ServiceID:             servicecatalog.ServiceProfile,
	}, profilev1connect.NewProfileServiceClient)
}

// setupTenancyClient creates and configures the partition client.
func setupTenancyClient(
	ctx context.Context,
	cfg aconfig.NotificationConfig) (tenancyv1connect.TenancyServiceClient, error) {
	return connection.NewServiceClient(ctx, &cfg, apis.ServiceTarget{
		Endpoint:              cfg.TenancyServiceURI,
		WorkloadAPITargetPath: cfg.TenancyServiceWorkloadAPITargetPath,
		ServiceID:             servicecatalog.ServiceTenancy,
	}, tenancyv1connect.NewTenancyServiceClient)
}

// setupConnectServer initialises and configures the Connect RPC server.
func setupConnectServer(ctx context.Context, sm security.Manager, workMan workerpool.Manager,
	notificationBusiness business.NotificationBusiness, layoutBusiness business.LayoutBusiness,
	retention handlers.RetentionRunner, retentionCallers []string) http.Handler {

	// Create handler with injected dependencies
	implementation := handlers.NewNotificationServer(workMan, notificationBusiness)

	auth := sm.GetAuthorizer(ctx)

	// Layer 1: TenancyAccessChecker verifies caller can access the partition.
	tenancyAccessChecker := authorizer.NewTenancyAccessChecker(auth, authz.NamespaceTenancyAccess)
	tenancyAccessInterceptor := connectInterceptors.NewTenancyAccessInterceptor(tenancyAccessChecker)

	// Layer 2: FunctionAccessInterceptor enforces per-RPC permissions from proto annotations.
	sd := notificationpb.File_notification_v1_notification_proto.Services().ByName("NotificationService")
	procMap := permissions.BuildProcedureMap(sd)
	functionChecker := authorizer.NewFunctionChecker(auth, permissions.ForService(sd).Namespace)
	functionAccessInterceptor := connectInterceptors.NewFunctionAccessInterceptor(functionChecker, procMap)

	defaultInterceptorList, err := connectInterceptors.DefaultList(
		ctx, sm.GetAuthenticator(ctx),
		tenancyAccessInterceptor, functionAccessInterceptor)
	if err != nil {
		util.Log(ctx).WithError(err).Fatal("main -- Could not create default interceptors")
	}

	server := connect.NewServer(defaultInterceptorList...)
	notificationv1connect.RegisterNotificationServiceHandler(server, implementation)

	mux := http.NewServeMux()
	// Send and TemplateSave carry batches of rendered message bodies (HTML email
	// included), so allow more than connect v2's 4 MiB default per message.
	connecthttp.Mount(mux, server, connecthttp.WithReadMaxBytes(maxRequestMessageBytes))
	mux.Handle("/openapi.yaml", apis.NewOpenAPIHandler(notificationAPISpecFile, nil))

	// Email layout API (JSON over HTTP): the same authentication, partition access check
	// and database tenancy binding as the Connect API (in that order); the handler
	// checks layout_manage / template_view.
	layoutAPI := httptor.AuthenticationMiddleware(
		httptor.TenancyAccessMiddleware(
			tenancy.ClaimsMiddleware(handlers.NewLayoutServer(layoutBusiness, functionChecker).Handler(), nil),
			tenancyAccessChecker),
		sm.GetAuthenticator(ctx))
	mux.Handle(handlers.LayoutPathPrefix, layoutAPI)
	mux.Handle(handlers.LayoutPathPrefix+"/", layoutAPI)

	// Trustage fires the retention job. It deletes across tenants, so the caller must be
	// authenticated and the handler admits only the services in RETENTION_CALLERS.
	mux.Handle(handlers.RetentionPath,
		httptor.AuthenticationMiddleware(handlers.NewRetentionServer(retention, retentionCallers), sm.GetAuthenticator(ctx)))

	return mux
}
