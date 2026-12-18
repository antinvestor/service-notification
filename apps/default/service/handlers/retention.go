package handlers

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/antinvestor/service-notification/apps/default/service/repository"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
)

// RetentionPath is where the Trustage schedule fires the retention job.
const RetentionPath = "/internal/retention/run"

// RetentionRunner is the retention job.
type RetentionRunner interface {
	Run(ctx context.Context) (repository.PurgeResult, error)
}

// RetentionServer serves POST /internal/retention/run. The job deletes across every
// tenant, so beyond authentication the caller must be a machine principal: a user token,
// however privileged inside its own tenant, is refused.
type RetentionServer struct {
	job RetentionRunner
}

// NewRetentionServer returns the handler for job.
func NewRetentionServer(job RetentionRunner) *RetentionServer {
	return &RetentionServer{job: job}
}

// ServeHTTP implements http.Handler.
func (h *RetentionServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !isServiceCaller(r.Context()) {
		util.Log(r.Context()).Warn("retention: rejected a caller that is not a service principal")
		http.Error(w, "retention requires a service principal", http.StatusForbidden)
		return
	}
	result, err := h.job.Run(r.Context())
	if err != nil {
		util.Log(r.Context()).WithError(err).Error("retention run failed")
		http.Error(w, "retention failed", http.StatusInternalServerError)
		return
	}
	util.Log(r.Context()).WithFields(map[string]any{
		"notifications": result.Notifications, "statuses": result.Statuses,
	}).Info("ephemeral route retention ran")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]int{
		"notifications_deleted": result.Notifications,
		"statuses_deleted":      result.Statuses,
	})
}

// isServiceCaller reports whether the claims belong to a machine principal: the
// internal-system role or a service token.
func isServiceCaller(ctx context.Context) bool {
	claims := security.ClaimsFromContext(ctx)
	if claims == nil {
		return false
	}
	return claims.IsInternalSystem() || claims.GetServiceName() != ""
}
