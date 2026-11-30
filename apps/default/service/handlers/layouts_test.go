package handlers_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/default/service/authz"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/handlers"
	"github.com/antinvestor/service-notification/apps/default/service/layouts"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/apps/default/tests"
	"github.com/antinvestor/service-notification/pkg/templating"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/security/authorizer"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// allowChecker grants the permissions it lists.
type allowChecker map[string]bool

func (a allowChecker) Check(_ context.Context, permission string) error {
	if a[permission] {
		return nil
	}
	return authorizer.NewPermissionDeniedError(security.ObjectRef{}, permission, security.SubjectRef{}, "test")
}

// fakeLayouts records calls and returns canned results.
type fakeLayouts struct {
	calls []string
	err   error
	got   any
}

func (f *fakeLayouts) Get(context.Context) (*business.LayoutView, error) {
	f.calls = append(f.calls, "get")
	return &business.LayoutView{Source: "default"}, f.err
}
func (f *fakeLayouts) Save(_ context.Context, l templating.Layout) (*business.LayoutView, error) {
	f.calls = append(f.calls, "save")
	f.got = l
	return &business.LayoutView{Source: "partition", Version: 1, Layout: l}, f.err
}
func (f *fakeLayouts) Preview(_ context.Context, r *business.LayoutPreviewRequest) (*business.LayoutPreview, error) {
	f.calls = append(f.calls, "preview")
	f.got = r
	return &business.LayoutPreview{HTML: "<p>x</p>", Wrapped: true}, f.err
}
func (f *fakeLayouts) Versions(_ context.Context, limit int) ([]*business.LayoutVersion, error) {
	f.calls = append(f.calls, fmt.Sprintf("versions:%d", limit))
	return []*business.LayoutVersion{}, f.err
}
func (f *fakeLayouts) Rollback(_ context.Context, v int) (*business.LayoutView, error) {
	f.calls = append(f.calls, fmt.Sprintf("rollback:%d", v))
	return &business.LayoutView{}, f.err
}
func (f *fakeLayouts) Delete(context.Context) (*business.LayoutView, error) {
	f.calls = append(f.calls, "delete")
	return &business.LayoutView{}, f.err
}

func do(t *testing.T, h http.Handler, method, path, body string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	out := map[string]any{}
	if rec.Body.Len() > 0 && rec.Header().Get("Content-Type") == "application/json" {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	}
	return rec.Code, out
}

func TestLayoutServer_Permissions(t *testing.T) {
	cases := []struct {
		name    string
		allowed allowChecker
		method  string
		path    string
		body    string
		want    int
	}{
		{"viewer reads", allowChecker{authz.PermissionTemplateView: true}, http.MethodGet, "/layout", "", http.StatusOK},
		{"viewer lists versions", allowChecker{authz.PermissionTemplateView: true}, http.MethodGet, "/layout/versions", "", http.StatusOK},
		{"viewer previews", allowChecker{authz.PermissionTemplateView: true}, http.MethodPost, "/layout/preview", "{}", http.StatusOK},
		{"viewer cannot save", allowChecker{authz.PermissionTemplateView: true}, http.MethodPut, "/layout", "{}", http.StatusForbidden},
		{"viewer cannot roll back", allowChecker{authz.PermissionTemplateView: true}, http.MethodPost, "/layout/rollback", `{"version":1}`, http.StatusForbidden},
		{"viewer cannot delete", allowChecker{authz.PermissionTemplateView: true}, http.MethodDelete, "/layout", "", http.StatusForbidden},
		{"manager saves", allowChecker{authz.PermissionLayoutManage: true}, http.MethodPut, "/layout", "{}", http.StatusOK},
		{"manager reads", allowChecker{authz.PermissionLayoutManage: true}, http.MethodGet, "/layout", "", http.StatusOK},
		{"nobody reads", allowChecker{}, http.MethodGet, "/layout", "", http.StatusForbidden},
		{"template manager alone cannot save", allowChecker{authz.PermissionTemplateManage: true}, http.MethodPut, "/layout", "{}", http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeLayouts{}
			h := handlers.NewLayoutServer(fake, tc.allowed).Handler()
			code, _ := do(t, h, tc.method, tc.path, tc.body)
			require.Equal(t, tc.want, code)
			if tc.want == http.StatusForbidden {
				require.Empty(t, fake.calls, "denied requests never reach the business layer")
			}
		})
	}
}

func TestLayoutServer_Requests(t *testing.T) {
	all := allowChecker{authz.PermissionLayoutManage: true}

	fake := &fakeLayouts{}
	h := handlers.NewLayoutServer(fake, all).Handler()
	code, body := do(t, h, http.MethodPut, "/layout", `{"brand":{"name":"Stawi CV","primary_color":"#0b8457"},"text_footer":"f"}`)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, templating.Layout{TextFooter: "f", Brand: templating.Brand{Name: "Stawi CV", PrimaryColor: "#0b8457"}}, fake.got)
	require.Equal(t, "partition", body["source"])
	require.Equal(t, "Stawi CV", body["brand"].(map[string]any)["name"])

	// A misspelt field is reported rather than dropped.
	code, body = do(t, h, http.MethodPut, "/layout", `{"brand":{"colour":"#000"}}`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Contains(t, body["message"], "colour")

	code, _ = do(t, h, http.MethodPost, "/layout/rollback", `{"version":3}`)
	require.Equal(t, http.StatusOK, code)
	code, _ = do(t, h, http.MethodGet, "/layout/versions?limit=7", "")
	require.Equal(t, http.StatusOK, code)
	code, _ = do(t, h, http.MethodGet, "/layout/versions?limit=x", "")
	require.Equal(t, http.StatusBadRequest, code)
	code, _ = do(t, h, http.MethodDelete, "/layout", "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, []string{"save", "rollback:3", "versions:7", "delete"}, fake.calls)

	code, _ = do(t, h, http.MethodPost, "/layout/preview", strings.Repeat(" ", 600<<10)+"{}")
	require.Equal(t, http.StatusRequestEntityTooLarge, code)

	code, _ = do(t, h, http.MethodPatch, "/layout", "{}")
	require.Equal(t, http.StatusMethodNotAllowed, code)
}

func TestLayoutServer_Errors(t *testing.T) {
	all := allowChecker{authz.PermissionLayoutManage: true}
	layoutErr := templating.ValidateLayout(templating.Layout{HTML: "<script></script>"})
	require.Error(t, layoutErr)
	for _, tc := range []struct {
		err      error
		status   int
		code     string
		problems bool
	}{
		{connect.NewError(connect.CodeInvalidArgument, layoutErr.Error()).WithCause(layoutErr), http.StatusBadRequest, "invalid_argument", true},
		{connect.NewError(connect.CodeNotFound, "none"), http.StatusNotFound, "not_found", false},
		{connect.NewError(connect.CodeAborted, "race"), http.StatusConflict, "aborted", false},
		{connect.NewError(connect.CodePermissionDenied, "no partition"), http.StatusForbidden, "permission_denied", false},
		{errors.New("database exploded with secrets"), http.StatusInternalServerError, "internal", false},
	} {
		h := handlers.NewLayoutServer(&fakeLayouts{err: tc.err}, all).Handler()
		code, body := do(t, h, http.MethodPut, "/layout", "{}")
		require.Equal(t, tc.status, code)
		require.Equal(t, tc.code, body["code"])
		require.NotContains(t, body["message"], "secrets", "internal errors are not echoed")
		if tc.problems {
			require.NotEmpty(t, body["problems"])
		}
	}
}

// LayoutAPISuite serves the layout API over HTTP against Postgres (row-level security
// in force) and Keto with the service's OPL, with callers holding only a role tuple:
// layout_manage reaches owners and admins through the OPL, reads reach template_view
// holders.
type LayoutAPISuite struct {
	tests.BaseTestSuite
}

func TestLayoutAPISuite(t *testing.T) {
	suite.Run(t, new(LayoutAPISuite))
}

func (s *LayoutAPISuite) TestRolesThroughOPL() {
	s.WithTestDependancies(s.T(), func(t *testing.T, dep *definition.DependencyOption) {
		svc, ctx, _, _ := s.CreateRestrictedService(t, dep)
		const tenantID, partitionID = "d9apitenantttttttttt", "d9apipartpppppppppppp"

		auth := svc.SecurityManager().GetAuthorizer(ctx)
		dbPool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
		repo := repository.NewLayoutRepository(ctx, dbPool, svc.WorkManager())
		server := handlers.NewLayoutServer(
			business.NewLayoutBusiness(repo, layouts.NewResolver(repo, nil)),
			authorizer.NewFunctionChecker(auth, authz.NamespaceNotifications))

		as := func(profileID string) http.Handler {
			api := tenancy.ClaimsMiddleware(server.Handler(), nil)
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				claims := &security.AuthenticationClaims{TenantID: tenantID, PartitionID: partitionID, AccessID: util.IDString()}
				claims.Subject = profileID
				api.ServeHTTP(w, r.WithContext(claims.ClaimsToContext(r.Context())))
			})
		}
		role := func(r string) string {
			profileID := "profile-" + r + "-" + util.RandomAlphaNumericString(6)
			require.NoError(t, auth.WriteTuple(ctx, security.RelationTuple{
				Object:   security.ObjectRef{Namespace: authz.NamespaceNotifications, ID: tenantID + "/" + partitionID},
				Relation: r,
				Subject:  security.SubjectRef{Namespace: authz.NamespaceProfile, ID: profileID},
			}))
			return profileID
		}
		save := `{"brand":{"name":"Acme","primary_color":"#112233"}}`

		for _, tc := range []struct {
			role       string
			read, save int
		}{
			{authz.RoleOwner, http.StatusOK, http.StatusOK},
			{authz.RoleAdmin, http.StatusOK, http.StatusOK},
			{authz.RoleOperator, http.StatusOK, http.StatusForbidden},
			{authz.RoleViewer, http.StatusOK, http.StatusForbidden},
			{authz.RoleMember, http.StatusForbidden, http.StatusForbidden},
		} {
			t.Run(tc.role, func(t *testing.T) {
				h := as(role(tc.role))
				code, _ := do(t, h, http.MethodGet, "/layout", "")
				require.Equal(t, tc.read, code, "read")
				code, body := do(t, h, http.MethodPut, "/layout", save)
				require.Equal(t, tc.save, code, "save: %v", body)
			})
		}

		admin := as(role(authz.RoleAdmin))
		code, body := do(t, admin, http.MethodGet, "/layout", "")
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, "partition", body["source"])
		require.Equal(t, "Acme", body["brand"].(map[string]any)["name"])
		require.InDelta(t, 2, body["version"], 0, "owner and admin each saved once")

		code, body = do(t, admin, http.MethodPut, "/layout", `{"html":"<p>no slot</p>"}`)
		require.Equal(t, http.StatusBadRequest, code)
		require.NotEmpty(t, body["problems"])

		code, body = do(t, admin, http.MethodPost, "/layout/preview", `{"html":"<p>Hi {{.name}}</p>","payload":{"name":"Ann"}}`)
		require.Equal(t, http.StatusOK, code)
		require.Contains(t, body["html"], "<p>Hi Ann</p>")
		require.Contains(t, body["html"], "Acme")

		code, body = do(t, admin, http.MethodPost, "/layout/rollback", `{"version":1}`)
		require.Equal(t, http.StatusOK, code)
		require.InDelta(t, 3, body["version"], 0)

		code, body = do(t, admin, http.MethodGet, "/layout/versions", "")
		require.Equal(t, http.StatusOK, code)
		require.Len(t, body["versions"], 3)

		code, body = do(t, admin, http.MethodDelete, "/layout", "")
		require.Equal(t, http.StatusOK, code)
		require.Equal(t, "default", body["source"])
	})
}
