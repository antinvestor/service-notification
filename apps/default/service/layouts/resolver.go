// Package layouts resolves the email layout a partition's HTML emails are sent in.
//
// A notification uses its own partition's layout, else the nearest ancestor
// partition's (up to the tenant's root partition), else the platform default. The
// walk never leaves the notification's tenant, so a partition never reads another
// tenant's layout. A partition whose latest change deleted its layout falls back
// the same way.
package layouts

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	tenancyv1 "buf.build/gen/go/antinvestor/tenancy/protocolbuffers/go/tenancy/v1"
	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/antinvestor/service-notification/pkg/templating"
	"github.com/pitabwire/frame/v3/cache"
	"github.com/pitabwire/frame/v3/telemetry"
	"github.com/pitabwire/util"
	"go.opentelemetry.io/otel/attribute"
)

// Where a resolved layout came from.
const (
	// SourcePartition is the partition's own layout.
	SourcePartition = "partition"
	// SourceInherited is an ancestor partition's layout, in the same tenant.
	SourceInherited = "inherited"
	// SourceDefault is the platform's built-in layout.
	SourceDefault = "default"
	// SourceNone means HTML bodies are sent without a layout (the built-in layout
	// is turned off and no partition in the chain has one).
	SourceNone = "none"
)

const (
	// DefaultCacheTTL bounds how long a resolved layout is reused. Changes made
	// through this replica (or any replica, with a shared cache) apply at once;
	// with a per-process cache other replicas see them within the TTL.
	DefaultCacheTTL = 2 * time.Minute
	// chainTTL bounds how long a partition's ancestor chain is reused.
	chainTTL = 10 * time.Minute
	// maxAncestors bounds the chain. The tenancy service returns at most a few
	// ancestors per call, so a deeper chain takes a further call from its top.
	maxAncestors = 16
)

// PartitionGetter reads partition ancestry from the tenancy service.
type PartitionGetter interface {
	GetPartitionParents(ctx context.Context, req *tenancyv1.GetPartitionParentsRequest) (
		*tenancyv1.GetPartitionParentsResponse, error)
}

// chainEndsTotal counts ancestor chains cut short because the tenancy service did
// not return (or let this service see) an ancestor, by reason. A cut chain makes
// a partition fall back past a layout it should have inherited.
var chainEndsTotal = telemetry.NewBusinessMetrics("service-notification").Counter(
	"email_layout_chain_truncated_total",
	"Email layout ancestor chains ended early because an ancestor was missing or not visible",
)

// Resolved is the layout a partition's emails are sent in.
type Resolved struct {
	Layout templating.Layout `json:"layout"`
	Source string            `json:"source"`
	// TenantID, PartitionID and Version identify the stored layout version used
	// (empty for the default).
	TenantID    string    `json:"tenant_id,omitempty"`
	PartitionID string    `json:"partition_id,omitempty"`
	Version     int       `json:"version,omitempty"`
	Author      string    `json:"author,omitempty"`
	CreatedAt   time.Time `json:"created_at,omitzero"`
}

// Wraps reports whether HTML bodies are put in a layout.
func (r Resolved) Wraps() bool { return r.Source != SourceNone }

// Resolver finds and caches partitions' layouts.
type Resolver struct {
	repo           repository.LayoutRepository
	partitions     PartitionGetter
	cache          cache.RawCache
	ttl            time.Duration
	defaultEnabled bool
}

// Option configures a Resolver.
type Option func(*Resolver)

// WithCacheTTL sets how long resolved layouts are cached (DefaultCacheTTL by default).
func WithCacheTTL(ttl time.Duration) Option {
	return func(r *Resolver) {
		if ttl > 0 {
			r.ttl = ttl
		}
	}
}

// WithDefaultLayout turns the platform's built-in layout on or off for partitions
// without a layout of their own (on by default).
func WithDefaultLayout(enabled bool) Option {
	return func(r *Resolver) { r.defaultEnabled = enabled }
}

// WithCache sets the cache resolved layouts are kept in (a process-local cache by
// default). A cache shared by every replica makes changes apply everywhere at once.
func WithCache(c cache.RawCache) Option {
	return func(r *Resolver) {
		if c != nil {
			r.cache = c
		}
	}
}

// NewResolver creates a layout resolver.
func NewResolver(repo repository.LayoutRepository, partitions PartitionGetter, opts ...Option) *Resolver {
	r := &Resolver{
		repo:           repo,
		partitions:     partitions,
		ttl:            DefaultCacheTTL,
		defaultEnabled: true,
	}
	for _, opt := range opts {
		opt(r)
	}
	if r.cache == nil {
		r.cache = cache.NewInMemoryCache()
	}
	return r
}

func (r *Resolver) fallback() Resolved {
	if r.defaultEnabled {
		return Resolved{Layout: templating.DefaultLayout(), Source: SourceDefault}
	}
	return Resolved{Source: SourceNone}
}

// Resolve returns the layout used for HTML emails sent in the given partition.
func (r *Resolver) Resolve(ctx context.Context, tenantID, partitionID string) (Resolved, error) {
	if tenantID == "" || partitionID == "" {
		return r.fallback(), nil
	}
	log := util.Log(ctx).WithFields(map[string]any{"tenant_id": tenantID, "partition_id": partitionID})

	gen, err := r.cache.Increment(ctx, generationKey(tenantID), 0)
	if err != nil {
		log.WithError(err).Warn("email layout cache unavailable, resolving without it")
	}
	key := fmt.Sprintf("layout:resolved:%s:%s:%d", tenantID, partitionID, gen)
	if err == nil {
		if raw, ok, getErr := r.cache.Get(ctx, key); getErr == nil && ok {
			var cached Resolved
			if json.Unmarshal(raw, &cached) == nil {
				return cached, nil
			}
		}
	}

	cacheable := err == nil
	resolved, err := r.resolve(ctx, tenantID, partitionID)
	if err != nil {
		return Resolved{}, err
	}
	if !cacheable {
		return resolved, nil
	}
	if raw, encErr := json.Marshal(resolved); encErr == nil {
		if setErr := r.cache.Set(ctx, key, raw, r.ttl); setErr != nil {
			log.WithError(setErr).Warn("could not cache the email layout")
		}
	}
	return resolved, nil
}

func (r *Resolver) resolve(ctx context.Context, tenantID, partitionID string) (Resolved, error) {
	chain, err := r.chain(ctx, tenantID, partitionID)
	if err != nil {
		return Resolved{}, err
	}
	// The chain names partitions of this tenant only, and the query is limited to the
	// tenant as well; the system scope lets it read the ancestors' rows.
	rows, err := r.repo.LatestIn(repository.SystemScope(ctx, "resolve email layout"), tenantID, chain)
	if err != nil {
		return Resolved{}, err
	}
	for i, id := range chain {
		row, ok := rows[id]
		if !ok || row.Action == models.LayoutActionDeleted {
			continue
		}
		source := SourcePartition
		if i > 0 {
			source = SourceInherited
		}
		return FromModel(row, source), nil
	}
	return r.fallback(), nil
}

// FromModel turns a stored layout version into a resolved layout.
func FromModel(row *models.EmailLayout, source string) Resolved {
	return Resolved{
		Layout:      LayoutOf(row),
		Source:      source,
		TenantID:    row.TenantID,
		PartitionID: row.PartitionID,
		Version:     row.LayoutVersion,
		Author:      row.CreatedBy,
		CreatedAt:   row.CreatedAt,
	}
}

// LayoutOf returns a stored version's layout content.
func LayoutOf(row *models.EmailLayout) templating.Layout {
	l := templating.Layout{HTML: row.HTML, TextHeader: row.TextHeader, TextFooter: row.TextFooter}
	if raw, err := json.Marshal(row.Brand); err == nil {
		_ = json.Unmarshal(raw, &l.Brand)
	}
	return l
}

// Invalidate drops every cached layout of the tenant: a change to one partition's
// layout can change what its descendants resolve to.
func (r *Resolver) Invalidate(ctx context.Context, tenantID string) {
	if _, err := r.cache.Increment(ctx, generationKey(tenantID), 1); err != nil {
		util.Log(ctx).WithError(err).WithField("tenant_id", tenantID).
			Warn("could not invalidate cached email layouts; they expire with the cache TTL")
	}
}

func generationKey(tenantID string) string { return "layout:generation:" + tenantID }

// chain returns the partition followed by its ancestors in the same tenant, nearest
// first.
func (r *Resolver) chain(ctx context.Context, tenantID, partitionID string) ([]string, error) {
	key := fmt.Sprintf("layout:chain:%s:%s", tenantID, partitionID)
	if raw, ok, err := r.cache.Get(ctx, key); err == nil && ok {
		var cached []string
		if json.Unmarshal(raw, &cached) == nil && len(cached) > 0 {
			return cached, nil
		}
	}

	chain, err := r.walk(ctx, tenantID, partitionID)
	if err != nil {
		return nil, err
	}
	if raw, err := json.Marshal(chain); err == nil {
		_ = r.cache.Set(ctx, key, raw, chainTTL)
	}
	return chain, nil
}

// walk asks the tenancy service for the partition's ancestors (one call per few
// levels) and keeps those of the same tenant, nearest first, up to the first that
// belongs to another tenant (the tenant root's parent is the platform root).
//
// A partition that is gone (NotFound) or that this service may not read
// (PermissionDenied) ends the chain: retrying would not help, and failing would
// fail every send. The tenancy service also leaves out ancestors the caller may
// not see; a gap in the returned chain ends it at the gap (a gap right above the
// partition itself cannot be told apart from a shorter chain). Both are logged and
// counted (email_layout_chain_truncated_total), since the partition then falls
// back past a layout it may have inherited. So is an ancestor in the DELETED
// state. The tenancy service's ancestor query does not leave out soft-deleted
// rows and does not report deleted_at; it refuses to remove a partition that
// still has children, so a removed ancestor is not expected, but the state is
// checked all the same.
func (r *Resolver) walk(ctx context.Context, tenantID, partitionID string) ([]string, error) {
	chain := []string{partitionID}
	if r.partitions == nil {
		return chain, nil
	}
	seen := map[string]struct{}{partitionID: {}}
	from := partitionID
	// expected is the id the next ancestor must have: the parent of the last one
	// kept. The partition's own parent is not known, so the first is not checked.
	expected := ""
	for len(chain) <= maxAncestors {
		parents, err := r.parents(ctx, from)
		if code := connect.CodeOf(err); code == connect.CodeNotFound || code == connect.CodePermissionDenied {
			r.chainEnded(ctx, tenantID, partitionID, from, code.String(), err)
			return chain, nil
		}
		if err != nil {
			return nil, err
		}
		if len(parents) == 0 {
			return chain, nil
		}
		for i, parent := range parents {
			id := parent.GetId()
			if expected != "" && id != expected {
				r.chainEnded(ctx, tenantID, partitionID, chain[len(chain)-1], "ancestor_not_returned", nil)
				return chain, nil
			}
			if _, loop := seen[id]; loop || id == "" || parent.GetTenantId() != tenantID || len(chain) > maxAncestors {
				return chain, nil
			}
			if parent.GetState() == commonv1.STATE_DELETED {
				r.chainEnded(ctx, tenantID, partitionID, id, "ancestor_deleted", nil)
				return chain, nil
			}
			chain = append(chain, id)
			seen[id] = struct{}{}
			expected = parent.GetParentId()
			if expected == "" {
				return chain, nil // the top of the tree
			}
			if i == len(parents)-1 {
				from = id // more above what this call returned
			}
		}
	}
	return chain, nil
}

func (r *Resolver) chainEnded(ctx context.Context, tenantID, partitionID, at, reason string, err error) {
	chainEndsTotal.Add(ctx, 1, attribute.String("reason", reason))
	log := util.Log(ctx).WithFields(map[string]any{
		"tenant_id": tenantID, "partition_id": partitionID, "chain_ends_at": at, "reason": reason,
	})
	if err != nil {
		log = log.WithError(err)
	}
	log.Warn("email layout ancestor chain ended early; the partition may not inherit an ancestor's layout")
}

// parents returns the partition's ancestors, nearest first.
func (r *Resolver) parents(ctx context.Context, id string) ([]*tenancyv1.PartitionObject, error) {
	resp, err := r.partitions.GetPartitionParents(ctx, &tenancyv1.GetPartitionParentsRequest{Id: id})
	if err != nil {
		return nil, fmt.Errorf("email layout: get parents of partition %s: %w", id, err)
	}
	// The tenancy service lists them from the top of the tree down.
	list := slices.Clone(resp.GetData())
	slices.Reverse(list)
	return list, nil
}
