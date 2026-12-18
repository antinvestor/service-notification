// Package credentials resolves per-connection provider credentials for integration
// workers from the message headers the notification service attaches when it queues
// an outbound notification.
package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"buf.build/gen/go/antinvestor/settingz/connectrpc/go/v2/settings/v1/settingsv1connect"
	settingsv1 "buf.build/gen/go/antinvestor/settingz/protocolbuffers/go/settings/v1"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/pkg/constants"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
)

// ErrNoConnection is returned when neither a connection nor a route id header is present.
var ErrNoConnection = errors.New("no connection credentials or route id header on message")

// DefaultCacheTTL bounds how long a resolved credential set is reused before the
// settings service is consulted again, so rotated secrets pick up without a restart.
const DefaultCacheTTL = 5 * time.Minute

// Resolver looks up credential maps stored as JSON in the settings service.
//
// The setting is addressed by connection name: the X-API_CONNECTION_CREDENTIALS header
// when present, otherwise the route id the notification was queued on. Both are
// attached by the notification service's out-queue step, so a route row plus one
// setting is enough to enable a provider for a partition.
//
// Connections belong to a partition: each lookup names the one ctx carries (see
// InRoutePartition), and cached values are kept per partition.
type Resolver struct {
	settingsCli settingsv1connect.SettingsServiceClient
	object      string
	objectID    string
	ttl         time.Duration

	mu    sync.Mutex
	cache map[string]cachedEntry
}

type cachedEntry struct {
	values    map[string]string
	expiresAt time.Time
}

// New creates a resolver for one integration's settings namespace.
func New(settingsCli settingsv1connect.SettingsServiceClient, integrationName, integrationID string) *Resolver {
	return &Resolver{
		settingsCli: settingsCli,
		object:      integrationName,
		objectID:    integrationID,
		ttl:         DefaultCacheTTL,
		cache:       map[string]cachedEntry{},
	}
}

// WithTTL overrides the cache lifetime; a zero or negative ttl disables caching.
func (r *Resolver) WithTTL(ttl time.Duration) *Resolver {
	r.ttl = ttl
	return r
}

// ConnectionName picks the settings key for a message from its headers.
func ConnectionName(headers map[string]string) string {
	if name := headers[constants.APIConnectionCredentialsHeaderName]; name != "" {
		return name
	}
	return headers[constants.RouteIDHeaderName]
}

// InRoutePartition returns ctx naming the partition that owns the message's route: the
// connection a message is sent with is that partition's, whoever the message is from.
// Messages without the route's partition (queued by an older notification service) keep
// the partition ctx already names, the notification's own.
func InRoutePartition(ctx context.Context, headers map[string]string) context.Context {
	tenantID := headers[constants.RouteTenantIDHeaderName]
	partitionID := headers[constants.RoutePartitionIDHeaderName]
	if tenantID == "" || partitionID == "" {
		return ctx
	}
	return util.SetTenancy(ctx, &security.AuthenticationClaims{TenantID: tenantID, PartitionID: partitionID})
}

// Resolve returns the credential map for the connection identified by the headers, read
// in the partition that owns the message's route.
func (r *Resolver) Resolve(ctx context.Context, headers map[string]string) (map[string]string, error) {
	ctx = InRoutePartition(ctx, headers)
	name := ConnectionName(headers)
	if name == "" {
		return nil, ErrNoConnection
	}
	return r.ResolveByName(ctx, name)
}

// ResolveByName returns the credential map stored under the given connection name in the
// partition ctx names.
func (r *Resolver) ResolveByName(ctx context.Context, name string) (map[string]string, error) {
	key := cacheKey(ctx, name)
	if values, ok := r.cached(key); ok {
		return values, nil
	}
	if r.settingsCli == nil {
		return nil, fmt.Errorf("credentials for connection %q: no settings service", name)
	}

	raw, err := r.fetch(ctx, &settingsv1.Setting{
		Name:     name,
		Object:   r.object,
		ObjectId: r.objectID,
		Module:   r.object,
	})
	if err != nil {
		return nil, fmt.Errorf("credentials for connection %q: %w", name, err)
	}

	if raw == "" {
		return nil, fmt.Errorf("credentials for connection %q: setting has no value", name)
	}

	var values map[string]string
	if err = json.Unmarshal([]byte(raw), &values); err != nil {
		return nil, fmt.Errorf("credentials for connection %q: value is not a JSON object of strings: %w", name, err)
	}

	r.store(key, values)
	return values, nil
}

// fetch reads a setting's value. Credentials are secret settings, whose value
// only ResolveSecret returns (to an account granted setting_secret_read), so
// it is tried first:
//   - NotFound reads as an empty value;
//   - Unimplemented (a settings service from before ResolveSecret) and
//     PermissionDenied (an account not granted setting_secret_read) fall
//     back to Get, which still serves non-secret settings;
//   - any other error fails closed.
func (r *Resolver) fetch(ctx context.Context, key *settingsv1.Setting) (string, error) {
	resolved, err := r.settingsCli.ResolveSecret(ctx, &settingsv1.ResolveSecretRequest{Key: key})
	if err == nil {
		return resolved.GetData().GetValue(), nil
	}
	//nolint:exhaustive // every other code fails closed
	switch connect.CodeOf(err) {
	case connect.CodeNotFound:
		return "", nil
	case connect.CodeUnimplemented, connect.CodePermissionDenied:
		resp, getErr := r.settingsCli.Get(ctx, &settingsv1.GetRequest{Key: key})
		if getErr != nil {
			return "", getErr
		}
		return resp.GetData().GetValue(), nil
	default:
		return "", err
	}
}

// Forget drops the cached connection identified by the headers, for example after the
// provider rejected its token.
func (r *Resolver) Forget(ctx context.Context, headers map[string]string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.cache, cacheKey(InRoutePartition(ctx, headers), ConnectionName(headers)))
}

// cacheKey is the connection's name in the partition ctx names.
func cacheKey(ctx context.Context, name string) string {
	tenancy := util.GetTenancy(ctx)
	if tenancy == nil {
		return "//" + name
	}
	return tenancy.GetTenantID() + "/" + tenancy.GetPartitionID() + "/" + name
}

func (r *Resolver) cached(key string) (map[string]string, bool) {
	if r.ttl <= 0 {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.cache[key]
	if !ok || time.Now().After(entry.expiresAt) {
		return nil, false
	}
	return entry.values, true
}

func (r *Resolver) store(key string, values map[string]string) {
	if r.ttl <= 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache[key] = cachedEntry{values: values, expiresAt: time.Now().Add(r.ttl)}
}
