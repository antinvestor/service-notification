package events

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	aconfig "github.com/antinvestor/service-notification/apps/default/config"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/data"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/pitabwire/frame/v3/frametests/definition"
	"github.com/pitabwire/frame/v3/frametests/deps/testnats"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

func TestLaneContext(t *testing.T) {
	ctx := t.Context()
	require.False(t, IsPriorityLane(ctx))
	require.True(t, IsPriorityLane(WithPriorityLane(ctx)))
	// Derived contexts keep the lane, so handlers' follow-up events stay on it.
	derived, cancel := context.WithTimeout(WithPriorityLane(ctx), time.Minute)
	defer cancel()
	require.True(t, IsPriorityLane(derived))
}

func TestLaneManagerDisabledWithoutURL(t *testing.T) {
	m := NewLaneManager(nil, nil, "  ")
	require.False(t, m.PriorityEnabled())
	require.Empty(t, m.Options())
}

// LaneSuite runs the lanes on a real JetStream server, configured like the deployment:
// one work-queue stream, one durable consumer per lane, a bounded ack-pending window.
type LaneSuite struct {
	frametests.FrameBaseTestSuite
	natsDSN data.DSN
}

func TestLaneSuite(t *testing.T) {
	suite.Run(t, new(LaneSuite))
}

func (s *LaneSuite) SetupSuite() {
	s.InitResourceFunc = func(_ context.Context) []definition.TestResource {
		return []definition.TestResource{testnats.New()}
	}
	s.FrameBaseTestSuite.SetupSuite()
	for _, dep := range s.Resources() {
		if ds := dep.GetDS(s.T().Context()); ds.IsQueue() {
			s.natsDSN = ds
			break
		}
	}
	s.Require().NotEmpty(s.natsDSN.String())
}

// laneQueueURL builds a JetStream queue URL in the shape of the deployment's EVENTS_QUEUE_URL.
func (s *LaneSuite) laneQueueURL(stream, lane string, maxAckPending int) string {
	subject := stream + ".internal." + lane
	return fmt.Sprintf("%s?jetstream=true&subject=%s&stream_name=%s&stream_subjects=%s.internal.%%3E"+
		"&stream_retention=workqueue&stream_storage=memory&consumer_durable_name=%s_%s"+
		"&consumer_filter_subject=%s&consumer_ack_policy=explicit&consumer_deliver_policy=all"+
		"&consumer_max_ack_pending=%d",
		s.natsDSN.String(), subject, stream, stream, stream, lane, subject, maxAckPending)
}

type slowEvent struct{ delay time.Duration }

func (e *slowEvent) Name() string                        { return "test.bulk" }
func (e *slowEvent) PayloadType() any                    { var s string; return &s }
func (e *slowEvent) Validate(context.Context, any) error { return nil }
func (e *slowEvent) Execute(ctx context.Context, _ any) error {
	select {
	case <-time.After(e.delay):
	case <-ctx.Done():
	}
	return nil
}

type otpObservation struct {
	at       time.Time
	priority bool
}

// otpEvent records when the latency-critical step ran and on which lane.
type otpEvent struct{ seen chan otpObservation }

func (e *otpEvent) Name() string                        { return "test.otp" }
func (e *otpEvent) PayloadType() any                    { var s string; return &s }
func (e *otpEvent) Validate(context.Context, any) error { return nil }
func (e *otpEvent) Execute(ctx context.Context, _ any) error {
	e.seen <- otpObservation{at: time.Now(), priority: IsPriorityLane(ctx)}
	return nil
}

// chainEvent is the first step of a send; it emits the next step from its own context
// the way the save and route handlers do.
type chainEvent struct{ lanes *LaneManager }

func (e *chainEvent) Name() string                        { return "test.chain" }
func (e *chainEvent) PayloadType() any                    { var s string; return &s }
func (e *chainEvent) Validate(context.Context, any) error { return nil }
func (e *chainEvent) Execute(ctx context.Context, payload any) error {
	if e.lanes == nil {
		return errors.New("lane manager not wired")
	}
	return e.lanes.Emit(ctx, "test.otp", *payload.(*string))
}

// A flood of slow bulk events must not delay a priority send: it runs on its own
// consumer, and the follow-up events it emits stay on that consumer.
func (s *LaneSuite) TestPriorityLaneBypassesBulkBacklog() {
	const (
		bulkCount     = 40
		bulkDelay     = 250 * time.Millisecond
		maxAckPending = 4
		// The backlog alone needs bulkCount*bulkDelay/maxAckPending = 2.5s to drain.
		backlogDrain   = bulkCount * bulkDelay / maxAckPending
		priorityBudget = time.Second
	)

	tests := []struct {
		name            string
		priorityEnabled bool
	}{
		{name: "priority lane configured", priorityEnabled: true},
		{name: "priority lane not configured waits behind the backlog", priorityEnabled: false},
	}

	for _, tt := range tests {
		s.Run(tt.name, func() {
			t := s.T()
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()

			stream := "lane" + util.RandomAlphaNumericString(8)
			cfg, err := config.FromEnv[aconfig.NotificationConfig]()
			require.NoError(t, err)
			cfg.RunServiceSecurely = false
			cfg.ServerPort = ""
			cfg.EventsQueueName = stream + ".events"
			cfg.EventsQueueURL = s.laneQueueURL(stream, "_queue", maxAckPending)
			if tt.priorityEnabled {
				cfg.EventsPriorityQueueURL = s.laneQueueURL(stream, "_priority", maxAckPending)
			}

			ctx, svc := frame.NewServiceWithContext(ctx, frame.WithConfig(&cfg), frametests.WithNoopDriver())
			defer svc.Stop(ctx)

			lanes := NewLaneManager(svc.EventsManager(), svc.QueueManager(), cfg.EventsPriorityQueueURL)
			seen := make(chan otpObservation, 1)
			opts := append(lanes.Options(), frame.WithRegisterEvents(
				&slowEvent{delay: bulkDelay}, &otpEvent{seen: seen}, &chainEvent{lanes: lanes}))
			svc.Init(ctx, opts...)
			require.NoError(t, svc.Run(ctx, ""))

			for i := range bulkCount {
				require.NoError(t, lanes.Emit(ctx, "test.bulk", fmt.Sprintf("bulk-%d", i)))
			}
			// Let the bulk consumer fill its ack-pending window before the priority send arrives.
			time.Sleep(2 * bulkDelay)

			sentAt := time.Now()
			require.NoError(t, lanes.Emit(WithPriorityLane(ctx), "test.chain", "otp"))

			select {
			case got := <-seen:
				latency := got.at.Sub(sentAt)
				t.Logf("priority send latency %s (bulk backlog drain at least %s)", latency, backlogDrain)
				require.True(t, tt.priorityEnabled, "without the lane the send must queue behind the backlog")
				require.True(t, got.priority, "follow-up event must stay on the priority lane")
			case <-time.After(priorityBudget):
				require.False(t, tt.priorityEnabled, "priority send must not wait for the bulk backlog")
			}
		})
	}
}
