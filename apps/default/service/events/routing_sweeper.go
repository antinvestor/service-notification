package events

import (
	"context"
	"fmt"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
)

const (
	// DefaultRoutingSweepInterval is how often lapsed routing claims are looked for.
	DefaultRoutingSweepInterval = time.Minute
	// DefaultRoutingSweepMaxAge bounds how old a release the sweeper acts on: rows left
	// unrouted long ago (before the routing markers existed) are never sent.
	DefaultRoutingSweepMaxAge = time.Hour
	// maxRoutingAttempts is how many routing steps a notification gets before the
	// sweeper fails it (step "routing") instead of routing it again.
	maxRoutingAttempts    = repository.MaxRoutingAttempts
	routingSweepBatch     = 200
	routingSweeperSubject = "service-notification-routing-sweeper"
)

// RoutingSweeper routes released notifications whose routing never happened: a claim
// whose emit was lost (pod killed, emit and un-claim both failed) or a save that never
// got to claim. Every pod may sweep; the routing claim lets exactly one route each one,
// and the routed marker stops a duplicate routing step.
type RoutingSweeper struct {
	eventMan          events.Manager
	repo              repository.NotificationRepository
	claimTimeout      time.Duration
	maxAge            time.Duration
	priorityTemplates func(context.Context) (map[string]struct{}, error)
}

// SweeperOption configures the sweeper.
type SweeperOption func(*RoutingSweeper)

// WithSweepMaxAge overrides DefaultRoutingSweepMaxAge.
func WithSweepMaxAge(maxAge time.Duration) SweeperOption {
	return func(s *RoutingSweeper) { s.maxAge = maxAge }
}

// WithSweepPriorityTemplates gives the ids of priority templates; swept sends using one
// go back on the priority lane.
func WithSweepPriorityTemplates(ids func(context.Context) (map[string]struct{}, error)) SweeperOption {
	return func(s *RoutingSweeper) { s.priorityTemplates = ids }
}

// NewRoutingSweeper sweeps notifications whose claim is older than claimTimeout (use the
// save handler's claim timeout).
func NewRoutingSweeper(eventMan events.Manager, repo repository.NotificationRepository, claimTimeout time.Duration,
	opts ...SweeperOption) *RoutingSweeper {
	s := &RoutingSweeper{eventMan: eventMan, repo: repo, claimTimeout: claimTimeout, maxAge: DefaultRoutingSweepMaxAge}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Sweep routes one batch of stuck notifications and reports how many it routed.
func (s *RoutingSweeper) Sweep(ctx context.Context) (int, error) {
	stuck, err := s.repo.ListRoutingStuck(ctx, s.claimTimeout, s.maxAge, routingSweepBatch)
	if err != nil || len(stuck) == 0 {
		return 0, err
	}
	priority := map[string]struct{}{}
	if s.priorityTemplates != nil {
		if priority, err = s.priorityTemplates(ctx); err != nil {
			return 0, err
		}
	}

	routed := 0
	for _, n := range stuck {
		nctx := notificationContext(ctx, n)
		if _, ok := priority[n.TemplateID]; ok && n.TemplateID != "" {
			nctx = WithPriorityLane(nctx)
		}
		if n.RoutingAttempts >= maxRoutingAttempts {
			if err = s.giveUp(nctx, n); err != nil {
				return routed, err
			}
			continue
		}
		claimed, claimErr := s.repo.ClaimRouting(nctx, n.GetID(), s.claimTimeout)
		if claimErr != nil {
			return routed, claimErr
		}
		if !claimed {
			continue
		}
		if emitErr := emitRouting(nctx, s.eventMan, n); emitErr != nil {
			_ = s.repo.UnclaimRouting(nctx, n.GetID())
			return routed, emitErr
		}
		util.Log(ctx).WithField("notification_id", n.GetID()).Warn("routed notification whose routing had lapsed")
		routed++
	}
	return routed, nil
}

// giveUp fails a notification whose routing lapsed maxRoutingAttempts times. Marking it
// routed first stops a late routing step from delivering it; if the FAILED status cannot
// be emitted the mark is undone, so the next sweep tries again.
//
// With a queue backlog longer than maxRoutingAttempts x the claim timeout, a notification
// whose routing step is still waiting is failed here rather than delivered late.
func (s *RoutingSweeper) giveUp(ctx context.Context, n *models.Notification) error {
	marker, ended, err := s.repo.MarkRouted(ctx, n.GetID(), nil)
	if err != nil || !ended {
		return err
	}
	defer func() {
		if err != nil {
			_ = s.repo.UnmarkRouted(ctx, n.GetID(), marker)
		}
	}()
	nStatus := &models.NotificationStatus{
		NotificationID: n.GetID(),
		State:          int32(commonv1.STATE_INACTIVE),
		Status:         int32(commonv1.STATUS_FAILED),
		Extra: data.JSONMap{
			"error": "routing did not complete after repeated attempts",
			"step":  "routing",
		},
	}
	nStatus.GenID(ctx)
	util.Log(ctx).WithField("notification_id", n.GetID()).Error("giving up routing notification")
	err = s.eventMan.Emit(ctx, NotificationStatusSaveEvent, nStatus)
	return err
}

// ValidateRoutingTiming checks that the sweep window outlasts every routing attempt, so a
// notification is either routed or failed before the sweeper stops looking at it.
func ValidateRoutingTiming(claimTimeout, sweepMaxAge time.Duration) error {
	if claimTimeout <= 0 {
		return fmt.Errorf("ROUTING_CLAIM_TIMEOUT must be positive, got %s", claimTimeout)
	}
	// The last routing attempt lapses, and the sweeper gives up, at about
	// maxRoutingAttempts x claimTimeout after the release.
	if need := time.Duration(maxRoutingAttempts) * claimTimeout; sweepMaxAge <= need {
		return fmt.Errorf("ROUTING_SWEEP_MAX_AGE (%s) must exceed %d x ROUTING_CLAIM_TIMEOUT (%s)",
			sweepMaxAge, maxRoutingAttempts, need)
	}
	return nil
}

// Run sweeps every interval until ctx ends.
func (s *RoutingSweeper) Run(ctx context.Context, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			if _, err := s.Sweep(ctx); err != nil {
				util.Log(ctx).WithError(err).Warn("routing sweep failed")
			}
		}
	}
}

// notificationContext acts as an internal service in the notification's partition, so
// the routing events carry its tenancy.
func notificationContext(ctx context.Context, n *models.Notification) context.Context {
	claims := &security.AuthenticationClaims{
		TenantID:    n.TenantID,
		PartitionID: n.PartitionID,
		AccessID:    n.AccessID,
		Roles:       []string{security.ConstantSystemInternalRole},
	}
	claims.Subject = routingSweeperSubject
	return claims.ClaimsToContext(ctx)
}
