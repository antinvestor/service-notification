package credentials

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/settingz/connectrpc/go/v2/settings/v1/settingsv1connect"
	settingsv1 "buf.build/gen/go/antinvestor/settingz/protocolbuffers/go/settings/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/service-notification/pkg/constants"
	"github.com/stretchr/testify/require"
)

// settingsStub is an in-process Connect settings service.
type settingsStub struct {
	settingsv1connect.UnimplementedSettingsServiceHandler
	values  map[string]string
	calls   atomic.Int32
	lastKey *settingsv1.Setting
}

func (s *settingsStub) Get(_ context.Context, req *settingsv1.GetRequest) (*settingsv1.GetResponse, error) {
	s.calls.Add(1)
	s.lastKey = req.GetKey()
	value, ok := s.values[req.GetKey().GetName()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "no such setting")
	}
	return &settingsv1.GetResponse{
		Data: &settingsv1.SettingObject{Key: req.GetKey(), Value: value},
	}, nil
}

func newResolver(t *testing.T, stub *settingsStub, ttl time.Duration) *Resolver {
	t.Helper()
	mux := http.NewServeMux()
	server := connect.NewServer()
	settingsv1connect.RegisterSettingsServiceHandler(server, stub)
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cli := settingsv1connect.NewSettingsServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
	return New(cli, "WhatsApp", "notification.whatsapp").WithTTL(ttl)
}

func TestConnectionName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		headers map[string]string
		want    string
	}{
		{name: "connection header wins", headers: map[string]string{
			constants.APIConnectionCredentialsHeaderName: "conn-a", constants.RouteIDHeaderName: "route-1"}, want: "conn-a"},
		{name: "route id fallback", headers: map[string]string{constants.RouteIDHeaderName: "route-1"}, want: "route-1"},
		{name: "nothing", headers: map[string]string{}, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, ConnectionName(tt.headers))
		})
	}
}

func TestResolve(t *testing.T) {
	t.Parallel()

	stub := &settingsStub{values: map[string]string{
		"route-1": `{"access_token":"tok","phone_number_id":"123"}`,
		"broken":  `not json`,
		"empty":   ``,
	}}
	resolver := newResolver(t, stub, time.Minute)
	ctx := context.Background()

	values, err := resolver.Resolve(ctx, map[string]string{constants.RouteIDHeaderName: "route-1"})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"access_token": "tok", "phone_number_id": "123"}, values)
	require.Equal(t, "WhatsApp", stub.lastKey.GetObject())
	require.Equal(t, "notification.whatsapp", stub.lastKey.GetObjectId())

	// Second resolve of the same connection is served from cache.
	_, err = resolver.Resolve(ctx, map[string]string{constants.RouteIDHeaderName: "route-1"})
	require.NoError(t, err)
	require.Equal(t, int32(1), stub.calls.Load())

	// Forget forces a fresh lookup.
	resolver.Forget(ctx, map[string]string{constants.RouteIDHeaderName: "route-1"})
	_, err = resolver.Resolve(ctx, map[string]string{constants.RouteIDHeaderName: "route-1"})
	require.NoError(t, err)
	require.Equal(t, int32(2), stub.calls.Load())

	_, err = resolver.Resolve(ctx, map[string]string{})
	require.ErrorIs(t, err, ErrNoConnection)

	_, err = resolver.ResolveByName(ctx, "missing")
	require.Error(t, err)
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))

	_, err = resolver.ResolveByName(ctx, "broken")
	require.ErrorContains(t, err, "not a JSON object")

	_, err = resolver.ResolveByName(ctx, "empty")
	require.ErrorContains(t, err, "no value")
}

func TestResolveWithoutCache(t *testing.T) {
	t.Parallel()

	stub := &settingsStub{values: map[string]string{"route-1": `{"k":"v"}`}}
	resolver := newResolver(t, stub, 0)
	ctx := context.Background()

	for range 3 {
		_, err := resolver.ResolveByName(ctx, "route-1")
		require.NoError(t, err)
	}
	require.Equal(t, int32(3), stub.calls.Load())
}

// secretSettingsStub is a settings service with ResolveSecret: secret holds
// values only ResolveSecret returns (Get refuses them, as settings does for
// secret settings); resolveErr makes ResolveSecret fail.
type secretSettingsStub struct {
	settingsStub
	secret       map[string]string
	resolveErr   *connect.Error
	resolveCalls atomic.Int32
}

func (s *secretSettingsStub) ResolveSecret(
	_ context.Context,
	req *settingsv1.ResolveSecretRequest,
) (*settingsv1.ResolveSecretResponse, error) {
	s.resolveCalls.Add(1)
	if s.resolveErr != nil {
		return nil, s.resolveErr
	}
	value, ok := s.secret[req.GetKey().GetName()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "setting not found")
	}
	return &settingsv1.ResolveSecretResponse{
		Data: &settingsv1.SettingObject{Key: req.GetKey(), Value: value, Secret: true},
	}, nil
}

func newSecretResolver(t *testing.T, stub *secretSettingsStub) *Resolver {
	t.Helper()
	mux := http.NewServeMux()
	server := connect.NewServer()
	settingsv1connect.RegisterSettingsServiceHandler(server, stub)
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cli := settingsv1connect.NewSettingsServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
	return New(cli, "WhatsApp", "notification.whatsapp").WithTTL(0)
}

func TestResolveByName_ReadsSecretsThroughResolveSecret(t *testing.T) {
	t.Parallel()
	stub := &secretSettingsStub{secret: map[string]string{"route-1": `{"access_token":"tok"}`}}
	r := newSecretResolver(t, stub)

	values, err := r.ResolveByName(t.Context(), "route-1")
	require.NoError(t, err)
	require.Equal(t, "tok", values["access_token"])
	require.Equal(t, int32(0), stub.calls.Load(), "Get is not used when ResolveSecret answers")
}

func TestResolveByName_ResolveSecretFallbacks(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		resolveErr *connect.Error
		wantValue  string
		wantErr    bool
		wantGets   int32
	}{
		{name: "not granted falls back to Get",
			resolveErr: connect.NewError(connect.CodePermissionDenied, "denied"), wantValue: "plain", wantGets: 1},
		{name: "missing setting has no value", wantErr: true},
		{name: "settings outage fails closed",
			resolveErr: connect.NewError(connect.CodeUnavailable, "down"), wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			stub := &secretSettingsStub{
				settingsStub: settingsStub{values: map[string]string{"route-1": `{"access_token":"plain"}`}},
				secret:       map[string]string{},
				resolveErr:   tt.resolveErr,
			}
			r := newSecretResolver(t, stub)

			values, err := r.ResolveByName(t.Context(), "route-1")
			require.Equal(t, tt.wantGets, stub.calls.Load())
			if tt.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantValue, values["access_token"])
		})
	}
}
