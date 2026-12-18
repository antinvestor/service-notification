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
	// DefaultRetentionBatch is the notifications one batch (one transaction) deletes.
	DefaultRetentionBatch = 5000
	// DefaultRetentionBudget bounds one run: it takes batches until one is short or this
	// much time has passed. It sits well below the 30 s HTTP write timeout the endpoint
	// is served under and the Trustage step's own timeout.
	DefaultRetentionBudget = 20 * time.Second
)

// RetentionResult is what one run deleted.
type RetentionResult struct {
	repository.PurgeResult
	// Batches is the number of batches taken.
	Batches int
	// More reports that the run stopped at its budget with a full last batch, so expired
	// rows probably remain for the next run.
	More bool
}

// Retention deletes the old notifications of ephemeral routes, in bounded batches within a time budget.
// It is fired by a Trustage schedule, not by a timer in this process.
type Retention struct {
	repo   repository.RetentionRepository
	age    time.Duration
	batch  int
	budget time.Duration
	now    func() time.Time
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

// WithRetentionBudget overrides DefaultRetentionBudget.
func WithRetentionBudget(budget time.Duration) RetentionOption {
	return func(r *Retention) { r.budget = budget }
}

// WithRetentionClock replaces the clock (tests).
func WithRetentionClock(now func() time.Time) RetentionOption {
	return func(r *Retention) { r.now = now }
}

// NewRetention returns the retention job over repo.
func NewRetention(repo repository.RetentionRepository, opts ...RetentionOption) *Retention {
	r := &Retention{repo: repo, age: DefaultRetentionAge, batch: DefaultRetentionBatch, budget: DefaultRetentionBudget, now: time.Now}
	for _, opt := range opts {
		opt(r)
	}
	return r
}

// Run deletes expired ephemeral-route notifications batch by batch (each batch its own
// transaction) until a batch is short, the budget is used or a batch fails.
func (r *Retention) Run(ctx context.Context) (RetentionResult, error) {
	var total RetentionResult
	start := r.now()
	for {
		batch, err := r.repo.PurgeEphemeral(ctx, r.now().Add(-r.age), r.batch)
		total.Notifications += batch.Notifications
		total.Statuses += batch.Statuses
		total.Batches++
		if err != nil {
			return total, err
		}
		if batch.Selected < r.batch {
			return total, nil
		}
		if r.now().Sub(start) >= r.budget {
			total.More = true
			return total, nil
		}
	}
}
