package business

import (
	"context"
	"time"

	"github.com/antinvestor/service-notification/apps/default/service/repository"
)

const (
	// DefaultRetentionAge is how old a notification on an ephemeral route must be before
	// the retention job deletes it.
	DefaultRetentionAge = 30 * 24 * time.Hour
	// DefaultRetentionBatch bounds the notifications one run deletes.
	DefaultRetentionBatch = 5000
)

// Retention deletes the old notifications of ephemeral routes, one bounded batch a run.
// It is fired by a Trustage schedule, not by a timer in this process.
type Retention struct {
	repo  repository.RetentionRepository
	age   time.Duration
	batch int
	now   func() time.Time
}

// RetentionOption configures Retention.
type RetentionOption func(*Retention)

// WithRetentionAge overrides DefaultRetentionAge.
func WithRetentionAge(age time.Duration) RetentionOption {
	return func(r *Retention) { r.age = age }
}

// WithRetentionBatch overrides DefaultRetentionBatch.
func WithRetentionBatch(batch int) RetentionOption {
	return func(r *Retention) { r.batch = batch }
}

// WithRetentionClock replaces the clock (tests).
func WithRetentionClock(now func() time.Time) RetentionOption {
	return func(r *Retention) { r.now = now }
}

// NewRetention returns the retention job over repo.
func NewRetention(repo repository.RetentionRepository, opts ...RetentionOption) *Retention {
	r := &Retention{repo: repo, age: DefaultRetentionAge, batch: DefaultRetentionBatch, now: time.Now}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Run deletes one batch of expired ephemeral-route notifications.
func (r *Retention) Run(ctx context.Context) (repository.PurgeResult, error) {
	return r.repo.PurgeEphemeral(ctx, r.now().Add(-r.age), r.batch)
}
