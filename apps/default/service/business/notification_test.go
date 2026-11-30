package business_test

import (
	"context"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/tests"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"google.golang.org/protobuf/types/known/structpb"
)

type NotificationTestSuite struct {
	tests.BaseTestSuite
}

func (nts *NotificationTestSuite) SetupSuite() {
	nts.BaseTestSuite.SetupSuite()

}

// Helper function removed - now using ServiceResources from CreateService

func TestNotificationSuite(t *testing.T) {
	suite.Run(t, new(NotificationTestSuite))
}

func (nts *NotificationTestSuite) TestNewNotificationBusiness() {

	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {

		_, _, resources := nts.CreateService(t, dep)

		t.Run("NewNotificationBusiness", func(t *testing.T) {
			if resources.NotificationBusiness == nil {
				t.Errorf("NewNotificationBusiness() = could not get a valid notificationBusiness")
			}
		})

	})
}

func (nts *NotificationTestSuite) Test_notificationBusiness_QueueIn() {

	testCases := []struct {
		name    string
		message *notificationv1.Notification
		want    *commonv1.StatusResponse
		wantErr bool
	}{
		{name: "NormalPassingQueueIn",

			message: &notificationv1.Notification{
				Id:        "justtestingId",
				Language:  "en",
				Recipient: &commonv1.ContactLink{ContactId: "epochTesting"},
				OutBound:  true,
				Data:      "Hello we are just testing things out",
			},
			wantErr: false,
			want: &commonv1.StatusResponse{
				Id:     "123456",
				State:  commonv1.STATE_CREATED,
				Status: commonv1.STATUS_UNKNOWN,
			},
		},
		{name: "NormalWithIDQueueIn",
			message: &notificationv1.Notification{
				Id:        "c2f4j7au6s7f91uqnojg",
				Language:  "en",
				Recipient: &commonv1.ContactLink{ContactId: "epochTesting"},
				Data:      "Hello we are just testing things out",
			},
			wantErr: false,
			want: &commonv1.StatusResponse{
				Id:     "c2f4j7au6s7f91uqnojg",
				State:  commonv1.STATE_CREATED,
				Status: commonv1.STATUS_UNKNOWN,
			},
		},
	}

	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {

		_, ctx, resources := nts.CreateService(t, dep)

		for _, tt := range testCases {
			t.Run(tt.name, func(t *testing.T) {
				got, err := resources.NotificationBusiness.QueueIn(ctx, tt.message)
				if (err != nil) != tt.wantErr {
					t.Errorf("QueueIn() error = %v, wantErr %v", err, tt.wantErr)
					return
				}
				if got.GetStatus() != tt.want.GetStatus() || got.GetState() != tt.want.GetState() {
					t.Errorf("QueueIn() got = %v, want %v", got, tt.want)
				}

				if tt.name == "NormalWithIDQueueIn" && got.GetId() != tt.want.GetId() {
					t.Errorf("QueueIn() expecting id %s to be reused, got : %s", tt.want.GetId(), got.GetId())
				}
			})
		}

	})
}

func (nts *NotificationTestSuite) Test_notificationBusiness_QueueOut() {

	testcases := []struct {
		name    string
		message *notificationv1.Notification
		want    *commonv1.StatusResponse
		wantErr bool
	}{
		{name: "NormalQueueOut",
			message: &notificationv1.Notification{
				Id:        "testingQueue_out",
				Language:  "en",
				Recipient: &commonv1.ContactLink{ContactId: "epochTesting"},
				Data:      "Hello we are just testing things out",
				Template:  "template.profilev1.contact.verification",
			},
			wantErr: false,
			want: &commonv1.StatusResponse{
				Id:     "c2f4j7au6s7f91uqnojg",
				State:  commonv1.STATE_CREATED,
				Status: commonv1.STATUS_QUEUED,
			},
		},

		{name: "NormalQueueOutWithXID",
			message: &notificationv1.Notification{
				Id:        "c2f4j7au6s7f91uqnojg",
				Language:  "en",
				Recipient: &commonv1.ContactLink{ContactId: "epochTesting"},
				Data:      "Hello we are just testing things out",
			},
			wantErr: false,
			want: &commonv1.StatusResponse{
				Id:     "c2f4j7au6s7f91uqnojg",
				State:  commonv1.STATE_CREATED,
				Status: commonv1.STATUS_QUEUED,
			},
		},
	}

	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {

		_, ctx, resources := nts.CreateService(t, dep)

		for _, tt := range testcases {
			t.Run(tt.name, func(t *testing.T) {
				got, err := resources.NotificationBusiness.QueueOut(ctx, tt.message)
				if (err != nil) != tt.wantErr {
					t.Errorf("QueueOut() error = %v, wantErr %v", err, tt.wantErr)
					return
				}
				if got.GetStatus() != tt.want.GetStatus() || got.GetState() != tt.want.GetState() {
					t.Errorf("QueueOut() got = %v, want %v", got, tt.want)
				}

				if tt.name == "NormalQueueOutWithXID" && got.GetId() != tt.want.GetId() {
					t.Errorf("QueueOut() expecting id %s to be reused, got : %s", tt.want.GetId(), got.GetId())
				}

				notif, err := frametests.WaitForConditionWithResult[notificationv1.Notification](ctx, func() (*notificationv1.Notification, error) {

					var nSlice []*notificationv1.Notification

					err0 := resources.NotificationBusiness.Search(ctx, &commonv1.SearchRequest{
						Cursor: &commonv1.PageCursor{
							Limit: 10,
							Page:  "",
						},
						IdQuery: got.GetId(),
					}, func(ctx context.Context, batch []*notificationv1.Notification) error {
						nSlice = append(nSlice, batch...)
						return nil
					})
					require.NoError(t, err0)

					if len(nSlice) == 0 {
						return nil, nil
					}

					return nSlice[0], nil
				}, 5*time.Second, 300*time.Millisecond)

				require.NoError(t, err)

				require.NotNil(t, notif)
				require.Equal(t, notif.GetId(), got.GetId())

			})
		}

	})
}

func (nts *NotificationTestSuite) Test_notificationBusiness_Release() {

	testcases := []struct {
		name       string
		releaseReq *notificationv1.ReleaseRequest
		want       *commonv1.StatusResponse
		wantErr    bool
	}{
		{name: "NormalRelease",

			releaseReq: &notificationv1.ReleaseRequest{
				Id:      []string{"testingQueue_out"},
				Comment: "testing releasing messages",
			},
			wantErr: false,
			want: &commonv1.StatusResponse{
				Id:         "c2f4j7au6s7f91uqnojg",
				State:      commonv1.STATE_ACTIVE,
				Status:     commonv1.STATUS_QUEUED,
				ExternalId: "total_externalisation",
			},
		},
	}

	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {

		_, ctx, resources := nts.CreateService(t, dep)

		for _, tt := range testcases {
			t.Run(tt.name, func(t *testing.T) {
				n := models.Notification{
					SenderContactID:  "epochTesting",
					Message:          "Hello we are just testing statuses out",
					NotificationType: "email",
					State:            int32(commonv1.STATE_ACTIVE.Number()),
					LanguageID:       "9bsv0s23l8og00vgjqa0",
				}
				n.AccessID = "testingAccessData"
				n.PartitionID = "test_partition-id"
				n.TenantID = "test_tenant-id"

				err := resources.NotificationRepo.Create(ctx, &n)
				if err != nil {
					t.Errorf("Status() error = %v could not store a notification for status checking", err)
					return
				}

				// Verify notification was created and can be retrieved
				retrievedNotifications, getErr := resources.NotificationRepo.GetByIDList(ctx, n.GetID())
				if getErr != nil {
					t.Errorf("Could not retrieve created notification: %v", getErr)
					return
				}
				t.Logf("Retrieved %d notifications after creation", len(retrievedNotifications))

				tt.releaseReq.Id = []string{n.GetID()}

				t.Logf("Releasing notification with ID: %s, IsReleased: %v", n.GetID(), n.IsReleased())

				resultPipe, err := resources.NotificationBusiness.Release(ctx, tt.releaseReq)
				if (err != nil) != tt.wantErr {
					t.Errorf("Release() error = %v, wantErr %v", err, tt.wantErr)
					return
				}

				if resultPipe == nil {
					t.Errorf("Release() expected non-nil result pipe")
					return
				}

				// Consume the results from the JobResultPipe with timeout
				responseCount := 0
				var got *commonv1.StatusResponse

				// Create a context with timeout - give more time for async event processing
				timeoutCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				defer cancel()

				t.Logf("Starting to read results from pipe...")
				for {
					result, ok := resultPipe.ReadResult(timeoutCtx)
					if !ok {
						t.Logf("Result pipe closed, received %d responses", responseCount)
						break // Channel closed
					}
					if result.IsError() {
						t.Errorf("Release() unexpected error from result pipe: %v", result.Error())
						break
					}
					releaseResp := result.Item() // Returns *notificationv1.ReleaseResponse
					responseCount++
					t.Logf("Received response %d with %d status items", responseCount, len(releaseResp.Data))
					if len(releaseResp.Data) > 0 && got == nil {
						// Get the first status response for comparison
						got = releaseResp.Data[0]
					}
				}

				require.GreaterOrEqual(t, responseCount, 1, "Release() expected at least 1 response")

				if got.GetStatus() != tt.want.GetStatus() || got.GetState() != tt.want.GetState() {
					t.Errorf("Release() got = %v, want %v", got, tt.want)
				}

				if got.GetId() != n.GetID() {
					t.Errorf("Release() expecting notification id to be reused")
				}
			})
		}

	})
}

func (nts *NotificationTestSuite) Test_notificationBusiness_Search() {

	templateExtra, _ := structpb.NewStruct(map[string]any{"template_id": "9bsv0s23l8og00vemail"})

	testcases := []struct {
		name       string
		search     *commonv1.SearchRequest
		leastCount int
		wantErr    bool
	}{
		{
			name:       "Normal Search",
			leastCount: 1,
			search:     &commonv1.SearchRequest{Query: ""},
			wantErr:    false,
		},
		{
			name:       "Search by template",
			leastCount: 1,
			search:     &commonv1.SearchRequest{Query: "", Extras: templateExtra},
			wantErr:    false,
		},
		{
			name:       "Search by message text",
			leastCount: 1,
			search:     &commonv1.SearchRequest{Query: "statuses"},
			wantErr:    false,
		},
		{
			name:       "Search by provider external id",
			leastCount: 1,
			search:     &commonv1.SearchRequest{Query: "ATXid_5f2c9e"},
			wantErr:    false,
		},
		{
			name:       "Search with no matching text",
			leastCount: 0,
			search:     &commonv1.SearchRequest{Query: "alien cryptic"},
			wantErr:    false,
		},
	}

	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {

		_, ctx, resources := nts.CreateService(t, dep)

		for _, tt := range testcases {
			t.Run(tt.name, func(t *testing.T) {

				nStatus := models.NotificationStatus{
					State:  int32(commonv1.STATE_ACTIVE.Number()),
					Status: int32(commonv1.STATUS_QUEUED.Number()),
				}

				nStatus.GenID(ctx)

				n := models.Notification{
					SenderContactID:  "epochTesting",
					Message:          "Hello we are just testing statuses out",
					NotificationType: "email",
					State:            int32(commonv1.STATE_ACTIVE.Number()),
					LanguageID:       "9bsv0s23l8og00vgjqa0",
					TemplateID:       "9bsv0s23l8og00vemail",
					StatusID:         nStatus.GetID(),
					ExternalID:       "ATXid_5f2c9e",
				}
				n.PartitionID = "test_partition-id"

				err := resources.NotificationRepo.Create(ctx, &n)
				if err != nil {
					t.Errorf("Search() error = %v could not store a notification", err)
					return
				}

				nStatus.NotificationID = n.GetID()

				err = resources.NotificationStatusRepo.Create(ctx, &nStatus)
				if err != nil {
					t.Errorf("Search() error = %v could not store a notification status", err)
					return
				}

				var notifications []*notificationv1.Notification
				err = resources.NotificationBusiness.Search(ctx, tt.search,
					func(_ context.Context, batch []*notificationv1.Notification) error {
						notifications = append(notifications, batch...)
						return nil
					})

				if (err != nil) != tt.wantErr {
					t.Errorf("Search() error = %v, wantErr %v", err, tt.wantErr)
					return
				}

				// Consume the results from the JobResultPipe with timeout
				resultCount := len(notifications)
				t.Logf("Received batch of %d notifications, total so far: %d", len(notifications), resultCount)

				require.GreaterOrEqual(t, resultCount, tt.leastCount, "Search() expected at least %d results", tt.leastCount)
				if tt.leastCount == 0 {
					require.Zero(t, resultCount, "Search() expected no results")
				}
			})
		}

	})
}

func (nts *NotificationTestSuite) Test_notificationBusiness_Status() {

	testcases := []struct {
		name      string
		statusReq *commonv1.StatusRequest
		want      *commonv1.StatusResponse
		wantErr   bool
	}{
		{name: "NormalStatus",
			statusReq: &commonv1.StatusRequest{
				Id: "testingQueue_out",
			},
			wantErr: false,
			want: &commonv1.StatusResponse{
				Id:     "c2f4j7au6s7f91uqnojg",
				State:  commonv1.STATE_DELETED,
				Status: commonv1.STATUS_FAILED,
			},
		},
	}

	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {

		_, ctx, resources := nts.CreateService(t, dep)

		for _, tt := range testcases {

			t.Run(tt.name, func(t *testing.T) {

				nStatus := models.NotificationStatus{
					State:  int32(commonv1.STATE_DELETED.Number()),
					Status: int32(commonv1.STATUS_FAILED.Number()),
				}

				nStatus.AccessID = "testingAccessData"
				nStatus.PartitionID = "test_partition-id"
				nStatus.GenID(ctx)

				releaseDate := time.Now()
				n := models.Notification{
					SenderContactID:  "epochTesting",
					Message:          "Hello we are just testing statuses out",
					NotificationType: "email",
					StatusID:         nStatus.GetID(),
					ReleasedAt:       &releaseDate,
					LanguageID:       "9bsv0s23l8og00vgjqa0",
				}

				n.ID = "c2f4j7au6s7f91uqnojg"
				n.AccessID = "testingAccessData"
				n.PartitionID = "test_partition-id"
				n.TenantID = "test_tenant-id"

				err := resources.NotificationRepo.Create(ctx, &n)
				if err != nil {
					t.Errorf("Status() error = %v could not store a notification for status checking", err)
					return
				}

				nStatus.NotificationID = n.GetID()
				err = resources.NotificationStatusRepo.Create(ctx, &nStatus)
				if err != nil {
					t.Errorf("Status() error = %v could not store a notification Status for status checking", err)
					return
				}

				tt.statusReq.Id = n.GetID()

				got, err := resources.NotificationBusiness.Status(ctx, tt.statusReq)
				if (err != nil) != tt.wantErr {
					t.Errorf("Status() error = %v, wantErr %v", err, tt.wantErr)
					return
				}
				if got.GetStatus() != tt.want.GetStatus() || got.GetState() != tt.want.GetState() {
					t.Errorf("Status() got = %v, want %v", got, tt.want)
				}

				if got.GetId() != n.GetID() {
					t.Errorf("Status() expecting notification id to be reused")
				}
			})
		}

	})
}

func (nts *NotificationTestSuite) Test_notificationBusiness_StatusUpdate() {

	testcases := []struct {
		name      string
		statusReq *commonv1.StatusUpdateRequest
		want      *commonv1.StatusResponse
		wantErr   bool
	}{
		{name: "NormalStatusUpdate",
			statusReq: &commonv1.StatusUpdateRequest{
				Id:         "testingQueue_out",
				State:      commonv1.STATE_INACTIVE,
				Status:     commonv1.STATUS_SUCCESSFUL,
				ExternalId: "total_externalisation",
			},
			wantErr: false,
			want: &commonv1.StatusResponse{
				Id:         "c2f4j7au6s7f91uqnojg",
				State:      commonv1.STATE_INACTIVE,
				Status:     commonv1.STATUS_SUCCESSFUL,
				ExternalId: "total_externalisation",
			},
		},
	}

	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {

		_, ctx, resources := nts.CreateService(t, dep)

		for _, tt := range testcases {
			t.Run(tt.name, func(t *testing.T) {
				releaseDate := time.Now()
				n := models.Notification{
					SenderContactID:  "epochTesting",
					Message:          "Hello we are just testing statuses out",
					NotificationType: "email",
					State:            int32(commonv1.STATE_ACTIVE.Number()),
					ReleasedAt:       &releaseDate,
					LanguageID:       "9bsv0s23l8og00vgjqa0",
				}
				n.AccessID = "testingAccessData"
				n.PartitionID = "test_partition-id"

				err := resources.NotificationRepo.Create(ctx, &n)
				if err != nil {
					t.Errorf("Status() error = %v could not store a notification for status checking", err)
					return
				}

				tt.statusReq.Id = n.GetID()

				got, err := resources.NotificationBusiness.StatusUpdate(ctx, tt.statusReq)
				if (err != nil) != tt.wantErr {
					t.Errorf("StatusUpdate() error = %v, wantErr %v", err, tt.wantErr)
					return
				}
				if got.GetState() != tt.want.GetState() {
					t.Errorf("Status() got = %v, want %v", got, tt.want)
				}

				if got.GetExternalId() != tt.want.GetExternalId() {
					t.Errorf("Status() got =%v, want %v", got.GetExternalId(), tt.want.GetExternalId())
				}

				if got.GetId() != n.GetID() {
					t.Errorf("Status() expecting notification id to be reused")
				}
			})
		}

	})
}

// TemplateSearch with a text query runs a full-text match on templates.searchable.
// The column used to be missing (SQLSTATE 42703), so every non-empty query failed.
func (nts *NotificationTestSuite) Test_notificationBusiness_TemplateSearch() {

	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {

		_, ctx, resources := nts.CreateService(t, dep)

		seed := []struct {
			name  string
			extra map[string]any
		}{
			{name: "template.opportunities.matches.ready", extra: map[string]any{"owner": "opportunities"}},
			{name: "template.opportunities.cv.stale_nudge", extra: map[string]any{"owner": "opportunities"}},
			{name: "Welcome Email", extra: map[string]any{"description": "onboarding greeting"}},
		}
		for _, sd := range seed {
			payload, err := structpb.NewStruct(map[string]any{"email": "Hello {{.name}}"})
			require.NoError(t, err)
			extra, err := structpb.NewStruct(sd.extra)
			require.NoError(t, err)
			_, err = resources.NotificationBusiness.TemplateSave(ctx, &notificationv1.TemplateSaveRequest{
				Name: sd.name, LanguageCode: "en", Data: payload, Extra: extra,
			})
			require.NoError(t, err)
		}

		testcases := []struct {
			name  string
			query string
			want  []string
		}{
			{name: "full dotted name", query: "template.opportunities.matches.ready",
				want: []string{"template.opportunities.matches.ready"}},
			{name: "one segment of a dotted name", query: "matches",
				want: []string{"template.opportunities.matches.ready"}},
			{name: "segment shared by two templates", query: "opportunities",
				want: []string{"template.opportunities.matches.ready", "template.opportunities.cv.stale_nudge"}},
			{name: "underscore segment", query: "nudge",
				want: []string{"template.opportunities.cv.stale_nudge"}},
			{name: "word of a plain name, case-insensitive", query: "welcome",
				want: []string{"Welcome Email"}},
			{name: "stemmed word", query: "emails", want: []string{"Welcome Email"}},
			{name: "string value in extra", query: "onboarding", want: []string{"Welcome Email"}},
			{name: "no match", query: "alien cryptic template", want: nil},
			// Seeded by 20191224_initialization.sql before the column existed:
			// proves the generated column backfills pre-existing rows.
			{name: "row created before the migration", query: "verification",
				want: []string{"template.profilev1.contact.verification"}},
			{name: "empty query lists all", query: "", want: []string{
				"template.profilev1.contact.verification",
				"template.opportunities.matches.ready", "template.opportunities.cv.stale_nudge", "Welcome Email",
			}},
		}

		for _, tt := range testcases {
			t.Run(tt.name, func(t *testing.T) {
				var names []string
				err := resources.NotificationBusiness.TemplateSearch(ctx,
					&notificationv1.TemplateSearchRequest{Query: tt.query, Count: 50},
					func(_ context.Context, batch []*notificationv1.Template) error {
						for _, tmpl := range batch {
							names = append(names, tmpl.GetName())
						}
						return nil
					})
				require.NoError(t, err)
				require.ElementsMatch(t, tt.want, names)
			})
		}
	})
}

func (nts *NotificationTestSuite) Test_notificationBusiness_TemplateSave() {

	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {

		_, ctx, resources := nts.CreateService(t, dep)

		const name = "template.test.upsert"

		save := func(t *testing.T, lang string, payload map[string]any, extra map[string]any) (*notificationv1.Template, error) {
			t.Helper()
			dataStruct, err := structpb.NewStruct(payload)
			require.NoError(t, err)
			req := &notificationv1.TemplateSaveRequest{Name: name, LanguageCode: lang, Data: dataStruct}
			if extra != nil {
				req.Extra, err = structpb.NewStruct(extra)
				require.NoError(t, err)
			}
			return resources.NotificationBusiness.TemplateSave(ctx, req)
		}

		templateCount := func(t *testing.T) int64 {
			t.Helper()
			count, err := resources.TemplateRepo.CountBy(ctx, map[string]any{"name": name})
			require.NoError(t, err)
			return count
		}

		var templateID string

		t.Run("first save creates template and data rows", func(t *testing.T) {
			tmpl, err := save(t, "en", map[string]any{
				"email":   "Hello {{.name}}",
				"sms":     "Hi {{.name}}",
				"subject": "Welcome aboard",
			}, map[string]any{"owner": "tests"})
			require.NoError(t, err)
			require.NotEmpty(t, tmpl.GetId())
			templateID = tmpl.GetId()

			require.EqualValues(t, 1, templateCount(t))
			require.Len(t, tmpl.GetData(), 2, "subject must not be stored as a channel")

			rows, err := resources.TemplateDataRepo.GetByTemplateID(ctx, templateID)
			require.NoError(t, err)
			require.Len(t, rows, 2)
			for _, row := range rows {
				require.NotEqual(t, "subject", row.Type)
				require.Equal(t, "Welcome aboard", row.Subject)
			}
		})

		t.Run("second save updates body in place", func(t *testing.T) {
			tmpl, err := save(t, "en", map[string]any{
				"email":   "Hello again {{.name}}",
				"subject": "Welcome back",
			}, map[string]any{"version": "2"})
			require.NoError(t, err)
			require.Equal(t, templateID, tmpl.GetId(), "template id must be stable across saves")
			require.EqualValues(t, 1, templateCount(t))
			require.Len(t, tmpl.GetData(), 2, "sms row from first save must be retained")

			langs, err := resources.LanguageRepo.GetByCode(ctx, "en")
			require.NoError(t, err)
			email, err := resources.TemplateDataRepo.GetByTemplateLanguageAndType(ctx, templateID, langs.GetID(), "email")
			require.NoError(t, err)
			require.Equal(t, "Hello again {{.name}}", email.Detail)
			require.Equal(t, "Welcome back", email.Subject)

			extra := tmpl.GetExtra().AsMap()
			require.Equal(t, "tests", extra["owner"], "existing extra keys are kept")
			require.Equal(t, "2", extra["version"], "new extra keys are merged")
		})

		t.Run("second language adds data rows without duplicating template", func(t *testing.T) {
			tmpl, err := save(t, "sw", map[string]any{"email": "Habari {{.name}}"}, nil)
			require.NoError(t, err)
			require.Equal(t, templateID, tmpl.GetId())
			require.EqualValues(t, 1, templateCount(t))
			require.Len(t, tmpl.GetData(), 3)

			codes := map[string]int{}
			for _, d := range tmpl.GetData() {
				codes[d.GetLanguage().GetCode()]++
			}
			require.Equal(t, 2, codes["en"])
			require.Equal(t, 1, codes["sw"])
		})

		t.Run("non string data value is rejected", func(t *testing.T) {
			_, err := save(t, "en", map[string]any{"email": 42}, nil)
			require.Error(t, err)
			require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
			require.EqualValues(t, 1, templateCount(t))
		})

		t.Run("missing name is rejected", func(t *testing.T) {
			_, err := resources.NotificationBusiness.TemplateSave(ctx, &notificationv1.TemplateSaveRequest{LanguageCode: "en"})
			require.Error(t, err)
			require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
		})
	})
}

func (nts *NotificationTestSuite) Test_notificationBusiness_TemplateSave_ValidatesHTMLBodies() {

	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {

		_, ctx, resources := nts.CreateService(t, dep)

		const brokenHTML = `<a href="{{.url}}>open</a>`
		const goodHTML = `<p>Hi {{.name}}</p><a href="{{.url}}">open</a><div>{{.report_html}}</div>`

		save := func(t *testing.T, name, lang string, payload map[string]any) (*notificationv1.Template, error) {
			t.Helper()
			dataStruct, err := structpb.NewStruct(payload)
			require.NoError(t, err)
			return resources.NotificationBusiness.TemplateSave(ctx,
				&notificationv1.TemplateSaveRequest{Name: name, LanguageCode: lang, Data: dataStruct})
		}
		templateCount := func(t *testing.T, name string) int64 {
			t.Helper()
			count, err := resources.TemplateRepo.CountBy(ctx, map[string]any{"name": name})
			require.NoError(t, err)
			return count
		}
		body := func(t *testing.T, templateID, lang, dataType string) string {
			t.Helper()
			language, err := resources.LanguageRepo.GetByCode(ctx, lang)
			require.NoError(t, err)
			row, err := resources.TemplateDataRepo.GetByTemplateLanguageAndType(ctx, templateID, language.GetID(), dataType)
			require.NoError(t, err)
			return row.Detail
		}

		cases := []struct {
			name    string
			payload map[string]any
			wantErr bool
		}{
			{name: "template.test.html.broken", payload: map[string]any{"html": brokenHTML, "text": "Hi {{.name}}"}, wantErr: true},
			{name: "template.test.html.unparsable", payload: map[string]any{"html": `<p>{{.name</p>`}, wantErr: true},
			{name: "template.test.html.good", payload: map[string]any{"html": goodHTML, "subject": "Hi {{.name}}"}},
			{name: "template.test.html.textonly", payload: map[string]any{"text": brokenHTML, "email": brokenHTML, "sms": brokenHTML}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				tmpl, err := save(t, tc.name, "en", tc.payload)
				if tc.wantErr {
					require.Error(t, err)
					require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
					require.ErrorContains(t, err, tc.name)
					require.ErrorContains(t, err, `language "en"`)
					require.ErrorContains(t, err, "html body")
					require.EqualValues(t, 0, templateCount(t, tc.name), "a rejected save stores nothing")
					return
				}
				require.NoError(t, err)
				require.EqualValues(t, 1, templateCount(t, tc.name))
				for dataType, want := range tc.payload {
					if dataType == "subject" {
						continue
					}
					require.Equal(t, want, body(t, tmpl.GetId(), "en", dataType))
				}
			})
		}

		t.Run("rejected update keeps the stored body and creates no language", func(t *testing.T) {
			const name = "template.test.html.update"
			tmpl, err := save(t, name, "en", map[string]any{"html": goodHTML})
			require.NoError(t, err)

			_, err = save(t, name, "en", map[string]any{"html": brokenHTML})
			require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
			require.Equal(t, goodHTML, body(t, tmpl.GetId(), "en", "html"))

			_, err = save(t, name, "xq", map[string]any{"html": brokenHTML})
			require.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
			_, err = resources.LanguageRepo.GetByCode(ctx, "xq")
			require.True(t, data.ErrorIsNoRows(err), "a rejected save must not create its language, got: %v", err)
		})
	})
}

func (nts *NotificationTestSuite) Test_notificationBusiness_QueueOut_UnknownTemplate() {

	nts.WithTestDependancies(nts.T(), func(t *testing.T, dep *definition.DependencyOption) {

		_, ctx, resources := nts.CreateService(t, dep)

		_, err := resources.NotificationBusiness.QueueOut(ctx, &notificationv1.Notification{
			Language:  "en",
			Template:  "template.does.not.exist",
			Recipient: &commonv1.ContactLink{ContactId: "epochTesting"},
		})
		require.Error(t, err)
		require.True(t, data.ErrorIsNoRows(err), "missing template must surface as not found, got: %v", err)
	})
}
