package credentials

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/settingz/connectrpc/go/v2/settings/v1/settingsv1connect"
	settingsv1 "buf.build/gen/go/antinvestor/settingz/protocolbuffers/go/settings/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/antinvestor/common/v3/interceptors"
	"github.com/antinvestor/service-notification/pkg/constants"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
)

// partitionedSettings holds each partition's settings ("tenant/partition" -> name ->
// value). With scoped it answers only from the partition the request names; without, a
// setting found in any partition answers, as older settings services do.
type partitionedSettings struct {
	settingsv1connect.UnimplementedSettingsServiceHandler
	values map[string]map[string]string
	scoped bool
	named  []string
}

func (s *partitionedSettings) ResolveSecret(
	ctx context.Context, req *settingsv1.ResolveSecretRequest,
) (*settingsv1.ResolveSecretResponse, error) {
	info, _ := connect.CallInfoForServerContext(ctx)
	partition := info.RequestHeader().Get("X-Tenant-Id") + "/" + info.RequestHeader().Get("X-Partition-Id")
	s.named = append(s.named, partition)
	for owner, values := range s.values {
		value, ok := values[req.GetKey().GetName()]
		if ok && (!s.scoped || owner == partition) {
			return &settingsv1.ResolveSecretResponse{Data: &settingsv1.SettingObject{Key: req.GetKey(), Value: value}}, nil
		}
	}
	return nil, connect.NewError(connect.CodeNotFound, "setting not found")
}

// newPartitionedResolver serves stub over HTTP to a client that sends the partition ctx
// names, as the platform's clients do.
func newPartitionedResolver(t *testing.T, stub *partitionedSettings) *Resolver {
	t.Helper()
	mux := http.NewServeMux()
	server := connect.NewServer()
	settingsv1connect.RegisterSettingsServiceHandler(server, stub)
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cli := settingsv1connect.NewSettingsServiceClient(connect.NewClient(
		connecthttp.NewTransport(srv.Client(), srv.URL), interceptors.NewPartitionInfoInterceptor("test")))
	return New(cli, "WhatsApp", "notification.whatsapp").WithTTL(time.Minute)
}

func inPartition(ctx context.Context, tenantID, partitionID string) context.Context {
	return util.SetTenancy(ctx, &security.AuthenticationClaims{TenantID: tenantID, PartitionID: partitionID})
}

// A message's connection is read in the partition that owns its route: a sign-in code
// from one partition on the platform's route uses the platform's credentials.
func TestResolve_NamesRoutePartition(t *testing.T) {
	t.Parallel()

	platformRoute := map[string]string{
		constants.TenantIDHeaderName: "t-sender", constants.PartitionIDHeaderName: "p-sender",
		constants.RouteIDHeaderName:       "route-platform",
		constants.RouteTenantIDHeaderName: "t-platform", constants.RoutePartitionIDHeaderName: "p-platform",
	}
	tests := []struct {
		name      string
		headers   map[string]string
		wantToken string
		wantNamed string
	}{
		{name: "platform route", headers: platformRoute, wantToken: "platform", wantNamed: "t-platform/p-platform"},
		{name: "the sender's own route", wantToken: "sender", wantNamed: "t-sender/p-sender", headers: map[string]string{
			constants.RouteIDHeaderName:       "route-sender",
			constants.RouteTenantIDHeaderName: "t-sender", constants.RoutePartitionIDHeaderName: "p-sender"}},
		{name: "message without the route's partition", wantToken: "sender", wantNamed: "t-sender/p-sender",
			headers: map[string]string{constants.RouteIDHeaderName: "route-sender"}},
	}
	for _, scoped := range []bool{false, true} {
		for _, tt := range tests {
			t.Run(map[bool]string{false: "unscoped settings: ", true: "scoped settings: "}[scoped]+tt.name, func(t *testing.T) {
				t.Parallel()
				stub := &partitionedSettings{scoped: scoped, values: map[string]map[string]string{
					"t-platform/p-platform": {"route-platform": `{"access_token":"platform"}`},
					"t-sender/p-sender":     {"route-sender": `{"access_token":"sender"}`},
				}}
				resolver := newPartitionedResolver(t, stub)
				ctx := inPartition(t.Context(), "t-sender", "p-sender")

				for range 2 { // the second is served from the cache
					values, err := resolver.Resolve(ctx, tt.headers)
					require.NoError(t, err)
					require.Equal(t, tt.wantToken, values["access_token"])
				}
				require.Equal(t, []string{tt.wantNamed}, stub.named)

				resolver.Forget(ctx, tt.headers)
				_, err := resolver.Resolve(ctx, tt.headers)
				require.NoError(t, err)
				require.Len(t, stub.named, 2, "a forgotten connection is read again")
			})
		}
	}
}

// Two partitions may use the same connection name: each gets its own, cached or not.
func TestResolve_CachesPerPartition(t *testing.T) {
	t.Parallel()
	resolver := newPartitionedResolver(t, &partitionedSettings{scoped: true, values: map[string]map[string]string{
		"t1/p1": {"main": `{"access_token":"one"}`},
		"t2/p2": {"main": `{"access_token":"two"}`},
	}})
	for range 2 {
		for partition, want := range map[[2]string]string{{"t1", "p1"}: "one", {"t2", "p2"}: "two"} {
			values, err := resolver.ResolveByName(inPartition(t.Context(), partition[0], partition[1]), "main")
			require.NoError(t, err)
			require.Equal(t, want, values["access_token"])
		}
	}
	_, err := resolver.ResolveByName(inPartition(t.Context(), "t3", "p3"), "main")
	require.Error(t, err)
}
