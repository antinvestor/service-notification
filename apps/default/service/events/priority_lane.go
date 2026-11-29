package events

import (
	"context"
	"strings"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/events"
	"github.com/pitabwire/frame/v3/queue"
)

// PriorityQueueReference names the publisher and subscriber of the latency-critical lane.
const PriorityQueueReference = "notification.events.priority"

type priorityLaneKey struct{}

// WithPriorityLane marks ctx so every event emitted under it, and every event those
// handlers emit in turn, travels on the priority lane.
func WithPriorityLane(ctx context.Context) context.Context {
	return context.WithValue(ctx, priorityLaneKey{}, true)
}

// IsPriorityLane reports whether ctx belongs to the priority lane.
func IsPriorityLane(ctx context.Context) bool {
	v, _ := ctx.Value(priorityLaneKey{}).(bool)
	return v
}

// LaneManager is an events.Manager that keeps latency-critical work (one-time codes,
// contact verification) off the shared events queue. Events emitted under a priority
// context go to a queue with its own consumer, so a backlog of bulk sends on the shared
// queue no longer delays them. Registration, lookup and the shared-queue handler are the
// wrapped manager's, so both lanes run the same event handlers.
type LaneManager struct {
	events.Manager
	qMan             queue.Manager
	priorityQueueURL string
}

// NewLaneManager wraps base. With an empty priorityQueueURL the priority lane is off and
// every event stays on the shared queue, exactly as without the wrapper.
func NewLaneManager(base events.Manager, qMan queue.Manager, priorityQueueURL string) *LaneManager {
	return &LaneManager{
		Manager:          base,
		qMan:             qMan,
		priorityQueueURL: strings.TrimSpace(priorityQueueURL),
	}
}

// PriorityEnabled reports whether the priority lane has its own queue.
func (m *LaneManager) PriorityEnabled() bool {
	return m.priorityQueueURL != ""
}

// Emit publishes to the priority queue when ctx is on the priority lane, otherwise to the
// shared events queue. The message format matches events.Manager.Emit, so either queue's
// handler can process it.
func (m *LaneManager) Emit(ctx context.Context, name string, payload any) error {
	if m.PriorityEnabled() && IsPriorityLane(ctx) {
		return m.qMan.Publish(ctx, PriorityQueueReference, payload, map[string]string{events.EventHeaderName: name})
	}
	return m.Manager.Emit(ctx, name, payload)
}

// PriorityHandler processes priority-queue messages with the shared registry and marks
// their context, so the events a handler emits stay on the priority lane.
func (m *LaneManager) PriorityHandler() queue.SubscribeWorker {
	return &priorityLaneHandler{inner: m.Handler()}
}

// Options registers the priority queue's publisher and subscriber; none when the lane is off.
func (m *LaneManager) Options() []frame.Option {
	if !m.PriorityEnabled() {
		return nil
	}
	return []frame.Option{
		frame.WithRegisterPublisher(PriorityQueueReference, m.priorityQueueURL),
		frame.WithRegisterSubscriber(PriorityQueueReference, m.priorityQueueURL, m.PriorityHandler()),
	}
}

type priorityLaneHandler struct {
	inner queue.SubscribeWorker
}

func (h *priorityLaneHandler) Handle(ctx context.Context, metadata map[string]string, message []byte) error {
	return h.inner.Handle(WithPriorityLane(ctx), metadata, message)
}
