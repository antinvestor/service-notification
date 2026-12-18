package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"
)

type fakeRetention struct{ runs int }

func (f *fakeRetention) Run(context.Context) (business.RetentionResult, error) {
	f.runs++
	return business.RetentionResult{PurgeResult: repository.PurgeResult{Notifications: 3, Statuses: 4}, Batches: 2, More: true}, nil
}

func call(t *testing.T, h http.Handler, method string, claims *security.AuthenticationClaims) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, RetentionPath, nil)
	if claims != nil {
		req = req.WithContext(claims.ClaimsToContext(req.Context()))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestRetentionHandlerAcceptsOnlyServiceCallers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		method string
		claims *security.AuthenticationClaims
		status int
		runs   int
	}{
		{name: "no claims", method: http.MethodPost, status: http.StatusForbidden},
		{name: "human user", method: http.MethodPost, claims: &security.AuthenticationClaims{}, status: http.StatusForbidden},
		{name: "internal role without a service identity", method: http.MethodPost,
			claims: &security.AuthenticationClaims{Roles: []string{security.ConstantSystemInternalRole}}, status: http.StatusForbidden},
		{name: "service account", method: http.MethodPost, claims: &security.AuthenticationClaims{ServiceName: "service-trustage"}, status: http.StatusOK, runs: 1},
		{name: "wrong method", method: http.MethodGet, claims: &security.AuthenticationClaims{ServiceName: "service-trustage"}, status: http.StatusMethodNotAllowed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			job := &fakeRetention{}
			rec := call(t, NewRetentionServer(job), tc.method, tc.claims)
			require.Equal(t, tc.status, rec.Code)
			require.Equal(t, tc.runs, job.runs)
			if tc.runs > 0 {
				require.JSONEq(t, `{"notifications_deleted":3,"statuses_deleted":4,"batches":2,"more":true}`, rec.Body.String())
			}
		})
	}
}
