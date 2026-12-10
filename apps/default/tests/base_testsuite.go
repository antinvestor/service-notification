package tests

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	aconfig "github.com/antinvestor/service-notification/apps/default/config"
	"github.com/antinvestor/service-notification/apps/default/service/authz"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/events"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/apps/default/tests/testketo"
	internaltests "github.com/antinvestor/service-notification/pkg/tests"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/frametests/deps/testpostgres"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
)

type BaseTestSuite struct {
	internaltests.BaseTestSuite
	ketoReadURI  string
	ketoWriteURI string
}

// ServiceResources holds all repositories and business object for easy reuse in tests
type ServiceResources struct {
	// Repositories
	NotificationRepo       repository.NotificationRepository
	NotificationStatusRepo repository.NotificationStatusRepository
	LanguageRepo           repository.LanguageRepository
	TemplateRepo           repository.TemplateRepository
	TemplateDataRepo       repository.TemplateDataRepository
	RouteRepo              repository.RouteRepository
	OptOutRepo             repository.OptOutRepository

	// Business layer
	NotificationBusiness business.NotificationBusiness
}

func (bs *BaseTestSuite) SetupSuite() {
	bs.InitResourceFunc = func(_ context.Context) []definition.TestResource {
		pg := testpostgres.NewWithOpts("service_notification",
			definition.WithUserName("ant"), definition.WithCredential("s3cr3t"))
		keto := testketo.NewWithOpts(
			definition.WithDependancies(pg),
			definition.WithEnableLogging(true),
		)
		return []definition.TestResource{pg, keto}
	}
	bs.FrameBaseTestSuite.SetupSuite()

	ctx := bs.T().Context()

	// Find Keto dependency and extract read/write URIs
	var ketoDep definition.DependancyConn
	for _, res := range bs.Resources() {
		if res.Name() == testketo.ImageName {
			ketoDep = res
			break
		}
	}
	bs.Require().NotNil(ketoDep, "keto dependency should be available")

	// Write API: default port (4467/tcp, first in port list)
	writeURL, err := url.Parse(string(ketoDep.GetDS(ctx)))
	bs.Require().NoError(err)
	bs.ketoWriteURI = writeURL.Host

	// Read API: port 4466/tcp (second in port list)
	readPort, err := ketoDep.PortMapping(ctx, "4466/tcp")
	bs.Require().NoError(err)
	bs.ketoReadURI = fmt.Sprintf("%s:%s", writeURL.Hostname(), readPort)
}

func (bs *BaseTestSuite) CreateService(
	t *testing.T,
	depOpts *definition.DependencyOption,
) (*frame.Service, context.Context, *ServiceResources) {
	svc, ctx, res, _ := bs.createService(t, depOpts, false)
	return svc, ctx, res
}

// CreateRestrictedService is CreateService with the runtime connected as a role that is
// neither superuser nor BYPASSRLS, as in the deployment, so row-level security applies.
// The returned repository connects as the database owner and bypasses RLS, for seeding
// rows in any partition.
func (bs *BaseTestSuite) CreateRestrictedService(
	t *testing.T,
	depOpts *definition.DependencyOption,
) (*frame.Service, context.Context, *ServiceResources, repository.NotificationRepository) {
	return bs.createService(t, depOpts, true)
}

func (bs *BaseTestSuite) createService(
	t *testing.T,
	depOpts *definition.DependencyOption,
	restricted bool,
) (*frame.Service, context.Context, *ServiceResources, repository.NotificationRepository) {

	ctx := t.Context()
	cfg, err := config.FromEnv[aconfig.NotificationConfig]()
	require.NoError(t, err)

	cfg.LogLevel = "debug"
	cfg.DatabaseMigrate = true
	cfg.DatabaseTraceQueries = false
	cfg.RunServiceSecurely = false
	cfg.ServerPort = ""

	res := depOpts.ByIsDatabase(ctx)
	testDS, cleanup, err0 := res.GetRandomisedDS(ctx, depOpts.Prefix())
	require.NoError(t, err0)

	t.Cleanup(func() {
		cleanup(ctx)
	})

	var ownerRepo repository.NotificationRepository
	if restricted {
		testDS, ownerRepo = bs.restrictedDS(t, testDS)
		cfg.DatabaseMigrate = false
	}

	cfg.EventsPriorityQueueURL = "mem://notification.priority." + util.RandomAlphaNumericString(8)
	cfg.DatabasePrimaryURL = []string{testDS.String()}
	cfg.DatabaseReplicaURL = []string{testDS.String()}

	// Configure real Keto authoriser URIs
	cfg.AuthorizationServiceReadURI = bs.ketoReadURI
	cfg.AuthorizationServiceWriteURI = bs.ketoWriteURI

	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithConfig(&cfg),
		frame.WithDatastore(),
		frametests.WithNoopDriver())
	t.Cleanup(func() { internaltests.StopWhenIdle(svc) })

	profileCli, tenancyCli := NewPeerClients(t)

	// Get managers from service (similar to main.go pattern)
	workMan := svc.WorkManager()
	dbPool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	qMan := svc.QueueManager()
	evtsMan := events.NewLaneManager(svc.EventsManager(), qMan, cfg.EventsPriorityQueueURL)

	// Initialise repositories (same as main.go lines 79-84)
	notificationRepo := repository.NewNotificationRepository(ctx, dbPool, workMan)
	notificationStatusRepo := repository.NewNotificationStatusRepository(ctx, dbPool, workMan)
	languageRepo := repository.NewLanguageRepository(ctx, dbPool, workMan)
	templateRepo := repository.NewTemplateRepository(ctx, dbPool, workMan)
	templateDataRepo := repository.NewTemplateDataRepository(ctx, dbPool, workMan)
	routeRepo := repository.NewRouteRepository(ctx, dbPool, workMan)
	optOutRepo := repository.NewOptOutRepository(ctx, dbPool, workMan)

	// Register event handlers with proper dependencies (same as main.go lines 92-98)
	svc.Init(ctx, append(evtsMan.Options(), frame.WithRegisterEvents(
		events.NewNotificationSave(ctx, evtsMan, notificationRepo, notificationStatusRepo),
		events.NewNotificationStatusSave(ctx, evtsMan, notificationRepo, notificationStatusRepo).
			WithFallbackRoutes(routeRepo, "").
			WithFallbackContacts(profileCli, optOutRepo),
		events.NewNotificationInRoute(ctx, qMan, evtsMan, notificationRepo, routeRepo),
		events.NewNotificationInQueue(ctx, qMan, evtsMan, notificationRepo, languageRepo, routeRepo, profileCli, notificationStatusRepo),
		events.NewNotificationOutRoute(ctx, evtsMan, profileCli, notificationRepo, routeRepo, optOutRepo),
		events.NewNotificationOutQueue(ctx, qMan, evtsMan, profileCli, tenancyCli, notificationRepo, notificationStatusRepo, languageRepo, templateRepo, templateDataRepo, routeRepo)))...)

	// Get absolute path to migrations directory using source file location
	// This file is in apps/default/service/tests, so migrations are at ../../migrations/0001
	migrationPath := "../../migrations/0001"
	t.Logf("Migration path: %s", migrationPath)

	if !restricted {
		err = repository.Migrate(ctx, svc.DatastoreManager(), migrationPath)
		require.NoError(t, err)
	}

	err = svc.Run(ctx, "")
	require.NoError(t, err)

	// Create business object with all dependencies
	notificationBusiness := business.NewNotificationBusiness(
		ctx,
		workMan,
		evtsMan,
		profileCli,
		tenancyCli,
		notificationRepo,
		notificationStatusRepo,
		languageRepo,
		templateRepo,
		templateDataRepo,
		routeRepo,
		business.WithStaffChecker(authz.NewStaffChecker(svc.SecurityManager().GetAuthorizer(ctx))),
		business.WithSensitiveTemplates(cfg.SensitiveTemplates...),
		business.WithPriorityTemplates(cfg.PriorityTemplates...),
		business.WithOptOuts(optOutRepo, cfg.InboundProviderServices...),
	)

	// Package all resources for easy reuse
	resources := &ServiceResources{
		NotificationRepo:       notificationRepo,
		NotificationStatusRepo: notificationStatusRepo,
		LanguageRepo:           languageRepo,
		TemplateRepo:           templateRepo,
		TemplateDataRepo:       templateDataRepo,
		RouteRepo:              routeRepo,
		OptOutRepo:             optOutRepo,
		NotificationBusiness:   notificationBusiness,
	}

	// Note: We don't call svc.Run() in tests since it tries to initialise publishers and start the server
	// Tests just need the service initialised with all dependencies

	return svc, ctx, resources, ownerRepo
}

// restrictedDS migrates the database as its owner, creates a login role without
// superuser or BYPASSRLS rights on it and returns that role's DSN, plus an owner
// repository for seeding.
func (bs *BaseTestSuite) restrictedDS(t *testing.T, ownerDS data.DSN) (data.DSN, repository.NotificationRepository) {
	ctx := t.Context()
	cfg, err := config.FromEnv[aconfig.NotificationConfig]()
	require.NoError(t, err)
	cfg.DatabaseMigrate = true
	cfg.RunServiceSecurely = false
	cfg.ServerPort = ""
	cfg.DatabasePrimaryURL = []string{ownerDS.String()}
	cfg.DatabaseReplicaURL = []string{ownerDS.String()}

	ctx, owner := frame.NewServiceWithContext(ctx, frame.WithConfig(&cfg), frame.WithDatastore(), frametests.WithNoopDriver())
	t.Cleanup(func() { internaltests.StopWhenIdle(owner) })
	owner.Init(ctx)
	require.NoError(t, repository.Migrate(ctx, owner.DatastoreManager(), "../../migrations/0001"))
	require.NoError(t, owner.Run(ctx, ""))

	role := "app_" + strings.ToLower(util.RandomAlphaNumericString(10))
	password := util.RandomAlphaNumericString(16)
	ownerPool := owner.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	db := ownerPool.DB(ctx, false)
	for _, stmt := range []string{
		fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD '%s' NOSUPERUSER NOBYPASSRLS", role, password),
		fmt.Sprintf("GRANT USAGE ON SCHEMA public TO %s", role),
		fmt.Sprintf("GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO %s", role),
		fmt.Sprintf("GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO %s", role),
	} {
		require.NoError(t, db.Exec(stmt).Error, stmt)
	}

	roleDS, err := ownerDS.WithUserAndPassword(role, password)
	require.NoError(t, err)
	return roleDS, repository.NewNotificationRepository(ctx, ownerPool, owner.WorkManager())
}

// WithAuthClaims adds authentication claims to a context for testing.
func (bs *BaseTestSuite) WithAuthClaims(ctx context.Context, tenantID, partitionID, profileID string) context.Context {
	claims := &security.AuthenticationClaims{
		TenantID:    tenantID,
		PartitionID: partitionID,
		AccessID:    util.IDString(),
		ContactID:   profileID,
		SessionID:   util.IDString(),
		DeviceID:    "test-device",
	}
	claims.Subject = profileID
	return claims.ClaimsToContext(ctx)
}

// SeedTenantAccess writes a tenancy_access member tuple so the profile can pass
// the TenancyAccessChecker (data access layer).
func (bs *BaseTestSuite) SeedTenantAccess(ctx context.Context, svc *frame.Service, tenantID, partitionID, profileID string) {
	auth := svc.SecurityManager().GetAuthorizer(ctx)
	tenancyPath := fmt.Sprintf("%s/%s", tenantID, partitionID)
	err := auth.WriteTuple(ctx, authz.BuildAccessTuple(tenancyPath, profileID))
	bs.Require().NoError(err, "failed to seed tenant access")
}

// SeedTenantRole writes functional permission tuples in the service_notification
// namespace for the given role. Uses tenancyPath (tenantID/partitionID) as object ID.
func (bs *BaseTestSuite) SeedTenantRole(ctx context.Context, svc *frame.Service, tenantID, partitionID, profileID, role string) {
	auth := svc.SecurityManager().GetAuthorizer(ctx)
	tenancyPath := fmt.Sprintf("%s/%s", tenantID, partitionID)

	permissions := authz.RolePermissions[role]
	tuples := make([]security.RelationTuple, 0, 1+len(permissions))

	tuples = append(tuples, security.RelationTuple{
		Object:   security.ObjectRef{Namespace: authz.NamespaceNotifications, ID: tenancyPath},
		Relation: role,
		Subject:  security.SubjectRef{Namespace: authz.NamespaceProfile, ID: profileID},
	})
	for _, perm := range permissions {
		tuples = append(tuples, security.RelationTuple{
			Object:   security.ObjectRef{Namespace: authz.NamespaceNotifications, ID: tenancyPath},
			Relation: authz.GrantedRelation(perm),
			Subject:  security.SubjectRef{Namespace: authz.NamespaceProfile, ID: profileID},
		})
	}

	err := auth.WriteTuples(ctx, tuples)
	bs.Require().NoError(err, "failed to seed tenant role")
}
