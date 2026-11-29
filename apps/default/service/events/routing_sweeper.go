package events

import (
	"context"
	"time"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
)

const (
	// DefaultRoutingSweepInterval is how often lapsed routing claims are looked for.
	DefaultRoutingSweepInterval = time.Minute
	routingSweepBatch           = 200
	routingSweeperSubject       = "service-notification-routing-sweeper"
)

// RoutingSweeper routes released notifications whose routing never happened: a claim
// whose emit was lost (pod killed, emit and un-claim both failed) or a save that never
// got to claim. Every pod may sweep; the routing claim lets exactly one route each one.
type RoutingSweeper struct {
	eventMan events.Manager
	repo     repository.NotificationRepository
	lease    time.Duration
}

// NewRoutingSweeper sweeps notifications unchanged for longer than lease.
func NewRoutingSweeper(eventMan events.Manager, repo repository.NotificationRepository, lease time.Duration) *RoutingSweeper {
	return &RoutingSweeper{eventMan: eventMan, repo: repo, lease: lease}
}

// Sweep routes one batch of stuck notifications and reports how many it routed.
func (s *RoutingSweeper) Sweep(ctx context.Context) (int, error) {
	stuck, err := s.repo.ListRoutingStuck(ctx, time.Now().Add(-s.lease), routingSweepBatch)
	if err != nil {
		return 0, err
	}
	routed := 0
	for _, n := range stuck {
		nctx := notificationContext(ctx, n)
		claimed, claimErr := s.repo.ClaimRouting(nctx, n.GetID(), s.lease)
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
