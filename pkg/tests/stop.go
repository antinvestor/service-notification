package tests

import (
	"context"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/queue"
)

const (
	drainTimeout  = 5 * time.Second
	drainInterval = 20 * time.Millisecond
	drainSettled  = 3
)

// StopWhenIdle stops svc once its queue subscribers have been idle for a few checks in a
// row (bounded by drainTimeout). Stopping while a handler still publishes races frame's
// publisher shutdown (queue/publisher.go Stop clearing the topic while publishGoCloud
// reads it), which the race detector reports.
func StopWhenIdle(svc *frame.Service) {
	ctx := context.Background()
	qm := svc.QueueManager()
	if inspector, ok := qm.(queue.Inspector); ok {
		deadline := time.Now().Add(drainTimeout)
		settled := 0
		for settled < drainSettled && time.Now().Before(deadline) {
			idle := true
			for _, info := range inspector.ListSubscribers() {
				sub, err := qm.GetSubscriber(info.Reference)
				if err == nil && !sub.IsIdle() {
					idle = false
					break
				}
			}
			if idle {
				settled++
			} else {
				settled = 0
			}
			time.Sleep(drainInterval)
		}
	}
	svc.Stop(ctx)
}
