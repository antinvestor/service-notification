package events

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/frame/v3/queue"
	"github.com/pitabwire/util"
)

var (
	// errRouteUnusable marks a route that cannot carry the notification until the route
	// configuration changes: no route id, no such route, or an invalid URI. Retrying does
	// not help, so the notification fails.
	errRouteUnusable = errors.New("route unusable")
	// errRouteUnavailable marks a route that could not be prepared right now (database or
	// queue connection trouble). The event is redelivered and the notification not failed.
	errRouteUnavailable = errors.New("route unavailable")
)

type routeByID interface {
	GetByID(ctx context.Context, id string) (*models.Route, error)
}

// maxRoutePublisherAttempts is how many deliveries of one notification may fail to open
// its route's queue before the notification fails. A URI that can never be opened (an
// unknown scheme, bad parameters) would otherwise be redelivered forever, while a
// queue outage still gets several redeliveries.
const maxRoutePublisherAttempts = 5

// publisherFailures counts failed queue opens per notification and route.
var publisherFailures sync.Map // notification id + "/" + route id -> *atomic.Int32

// routeRegistration serialises publisher registration per route, so concurrent first
// sends to a route register one publisher instead of racing to replace each other's.
var routeRegistration sync.Map // route id -> *sync.Mutex

// publishToRoute publishes to the route's queue, first registering the route's publisher
// when this process has not used the route yet (after every restart). Errors wrap
// errRouteUnusable or errRouteUnavailable when the route could not be prepared; other
// errors come from the publish itself.
func publishToRoute(ctx context.Context, qMan queue.Manager, routes routeByID, notificationID, routeID string,
	payload []byte, metadata map[string]string) error {
	if routeID == "" {
		return fmt.Errorf("%w: notification has no route", errRouteUnusable)
	}
	if _, err := qMan.GetPublisher(routeID); err != nil {
		if err = registerRoutePublisher(ctx, qMan, routes, routeID); err != nil {
			return countPublisherFailure(notificationID, routeID, err)
		}
		publisherFailures.Delete(notificationID + "/" + routeID)
	}
	return qMan.Publish(ctx, routeID, payload, metadata)
}

func registerRoutePublisher(ctx context.Context, qMan queue.Manager, routes routeByID, routeID string) error {
	lock, _ := routeRegistration.LoadOrStore(routeID, &sync.Mutex{})
	mu := lock.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()

	if _, err := qMan.GetPublisher(routeID); err == nil {
		return nil
	}

	route, err := routes.GetByID(ctx, routeID)
	if err != nil {
		if data.ErrorIsNoRows(err) {
			return fmt.Errorf("%w: route %s does not exist", errRouteUnusable, routeID)
		}
		return fmt.Errorf("%w: loading route %s: %w", errRouteUnavailable, routeID, err)
	}
	if !data.DSN(route.Uri).Valid() {
		return fmt.Errorf("%w: route %s has no valid queue uri", errRouteUnusable, routeID)
	}
	if err = qMan.AddPublisher(ctx, route.ID, route.Uri); err != nil {
		return fmt.Errorf("%w: registering publisher for route %s: %w", errPublisherOpen, routeID, err)
	}
	return nil
}

// errPublisherOpen marks a route whose queue could not be opened; it is retried up to
// maxRoutePublisherAttempts times per notification (countPublisherFailure).
var errPublisherOpen = fmt.Errorf("%w: queue could not be opened", errRouteUnavailable)

// countPublisherFailure turns the last allowed queue-open failure of a notification into
// a permanent route failure.
func countPublisherFailure(notificationID, routeID string, err error) error {
	if !errors.Is(err, errPublisherOpen) {
		return err
	}
	key := notificationID + "/" + routeID
	counter, _ := publisherFailures.LoadOrStore(key, &atomic.Int32{})
	if counter.(*atomic.Int32).Add(1) < maxRoutePublisherAttempts {
		return err
	}
	publisherFailures.Delete(key)
	// %v, not %w: the result must no longer read as the retryable errRouteUnavailable.
	return fmt.Errorf("%w: route %s: queue could not be opened after %d attempts: %v",
		errRouteUnusable, routeID, maxRoutePublisherAttempts, err)
}

// routeFailure settles a failed publish. A route that cannot be prepared right now is
// redelivered without touching the notification; any other failure fails the
// notification once and is not redelivered.
func routeFailure(ctx context.Context, logger *util.LogEntry, eventMan events.Manager,
	n *models.Notification, err error) error {
	logger = logger.WithError(err).WithField("route_id", n.RouteID)
	if errors.Is(err, errRouteUnavailable) {
		logger.Warn("route not available yet, redelivering")
		return err
	}

	step := "publish_to_queue"
	switch {
	case n.RouteID == "":
		step = "validate_route"
	case errors.Is(err, errRouteUnusable):
		step = "load_route"
	}
	logger.WithField("step", step).Error("could not publish to route, failing notification")

	nStatus := &models.NotificationStatus{
		NotificationID: n.GetID(),
		State:          int32(commonv1.STATE_INACTIVE),
		Status:         int32(commonv1.STATUS_FAILED),
		Extra: data.JSONMap{
			"error": err.Error(),
			"step":  step,
		},
	}
	nStatus.GenID(ctx)
	return eventMan.Emit(ctx, NotificationStatusSaveEvent, nStatus)
}
