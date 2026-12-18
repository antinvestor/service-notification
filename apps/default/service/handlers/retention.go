package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
)

// RetentionPath is where the Trustage schedule fires the retention job.
const RetentionPath = "/internal/retention/run"

// RetentionRunner is the retention job.
type RetentionRunner interface {
	Run(ctx context.Context) (business.RetentionResult, error)
}

// RetentionServer serves POST /internal/retention/run. The job deletes across every
// tenant, so beyond authentication the caller must be one of the named services: a user
// token, however privileged inside its own tenant or in the root partition, and any other
// service account, are refused.
type RetentionServer struct {
	job     RetentionRunner
	callers map[string]struct{}
}

// NewRetentionServer returns the handler for job, which only the service names in
// callers (the service_name claim) may run. With none, every caller is refused.
func NewRetentionServer(job RetentionRunner, callers []string) *RetentionServer {
	allowed := make(map[string]struct{}, len(callers))
	for _, name := range callers {
		if name = strings.TrimSpace(name); name != "" {
			allowed[name] = struct{}{}
		}
	}
	return &RetentionServer{job: job, callers: allowed}
}

// ServeHTTP implements http.Handler.
func (h *RetentionServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.isAllowedCaller(r.Context()) {
		util.Log(r.Context()).Warn("retention: rejected a caller that is not a retention service")
		http.Error(w, "retention is restricted to its scheduler", http.StatusForbidden)
		return
	}
	result, err := h.job.Run(r.Context())
	if err != nil {
		util.Log(r.Context()).WithError(err).Error("retention run failed")
		http.Error(w, "retention failed", http.StatusInternalServerError)
		return
	}
	util.Log(r.Context()).WithFields(map[string]any{
		"notifications": result.Notifications, "statuses": result.Statuses, "batches": result.Batches, "more": result.More,
	}).Info("ephemeral route retention ran")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"notifications_deleted": result.Notifications,
		"statuses_deleted":      result.Statuses,
		"batches":               result.Batches,
		"more":                  result.More,
	})
}

// isAllowedCaller reports whether the claims name one of the allowed services. Only the
// service_name claim counts: the subject and the internal role do not, since a person or
// another service account can hold either.
func (h *RetentionServer) isAllowedCaller(ctx context.Context) bool {
	claims := security.ClaimsFromContext(ctx)
	if claims == nil {
		return false
	}
	_, ok := h.callers[strings.TrimSpace(claims.GetServiceName())]
	return ok
}
