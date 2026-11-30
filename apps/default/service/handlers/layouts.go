package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"connectrpc.com/connect/v2"
	"github.com/antinvestor/service-notification/apps/default/service/authz"
	"github.com/antinvestor/service-notification/apps/default/service/business"
	"github.com/antinvestor/service-notification/pkg/templating"
	"github.com/pitabwire/frame/v3/security/authorizer"
	"github.com/pitabwire/util"
)

// LayoutPathPrefix is where the email layout API is served.
const LayoutPathPrefix = "/layout"

// maxLayoutRequestBytes bounds a layout request body (a layout plus a sample body).
const maxLayoutRequestBytes = 512 << 10

// PermissionChecker checks the caller's functional permission in its partition.
type PermissionChecker interface {
	Check(ctx context.Context, permission string) error
}

// LayoutServer serves the email layout API of the caller's partition as JSON:
//
//	GET    /layout             the layout in force (own, inherited or default)
//	PUT    /layout             save a new version and make it the partition's layout
//	DELETE /layout             delete the partition's own layout (fall back to the parent's)
//	POST   /layout/preview     render a sample body in a layout
//	GET    /layout/versions    the partition's versions, newest first (?limit=)
//	POST   /layout/rollback    {"version": n}: restore an earlier version as a new version
//
// Changes need layout_manage; reads and previews need layout_manage or template_view.
type LayoutServer struct {
	layouts business.LayoutBusiness
	checker PermissionChecker
}

// NewLayoutServer creates the email layout API handler.
func NewLayoutServer(layouts business.LayoutBusiness, checker PermissionChecker) *LayoutServer {
	return &LayoutServer{layouts: layouts, checker: checker}
}

// Handler returns the API's routes.
func (s *LayoutServer) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+LayoutPathPrefix, s.read(s.get))
	mux.HandleFunc("PUT "+LayoutPathPrefix, s.manage(s.save))
	mux.HandleFunc("DELETE "+LayoutPathPrefix, s.manage(s.remove))
	mux.HandleFunc("POST "+LayoutPathPrefix+"/preview", s.read(s.preview))
	mux.HandleFunc("GET "+LayoutPathPrefix+"/versions", s.read(s.versions))
	mux.HandleFunc("POST "+LayoutPathPrefix+"/rollback", s.manage(s.rollback))
	return mux
}

type handlerFunc func(w http.ResponseWriter, r *http.Request) (any, error)

// manage admits callers holding layout_manage.
func (s *LayoutServer) manage(next handlerFunc) http.HandlerFunc {
	return s.serve(next, authz.PermissionLayoutManage)
}

// read admits callers holding layout_manage or template_view.
func (s *LayoutServer) read(next handlerFunc) http.HandlerFunc {
	return s.serve(next, authz.PermissionLayoutManage, authz.PermissionTemplateView)
}

func (s *LayoutServer) serve(next handlerFunc, anyOf ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := s.authorise(r.Context(), anyOf); err != nil {
			status := authorizer.ToHTTPStatusCode(err)
			if status != http.StatusForbidden {
				util.Log(r.Context()).WithError(err).Warn("email layout permission check failed")
			}
			writeJSON(w, status, errorBody{Code: "permission_denied", Message: "permission denied"})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxLayoutRequestBytes)
		result, err := next(w, r)
		if err != nil {
			writeError(r.Context(), w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

func (s *LayoutServer) authorise(ctx context.Context, anyOf []string) error {
	var err error
	for _, permission := range anyOf {
		if err = s.checker.Check(ctx, permission); err == nil {
			return nil
		}
	}
	return err
}

func (s *LayoutServer) get(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.layouts.Get(r.Context())
}

func (s *LayoutServer) save(_ http.ResponseWriter, r *http.Request) (any, error) {
	var layout templating.Layout
	if err := decode(r, &layout); err != nil {
		return nil, err
	}
	return s.layouts.Save(r.Context(), layout)
}

func (s *LayoutServer) remove(_ http.ResponseWriter, r *http.Request) (any, error) {
	return s.layouts.Delete(r.Context())
}

func (s *LayoutServer) preview(_ http.ResponseWriter, r *http.Request) (any, error) {
	req := &business.LayoutPreviewRequest{}
	if err := decode(r, req); err != nil {
		return nil, err
	}
	return s.layouts.Preview(r.Context(), req)
}

type versionsResponse struct {
	Versions []*business.LayoutVersion `json:"versions"`
}

func (s *LayoutServer) versions(_ http.ResponseWriter, r *http.Request) (any, error) {
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return nil, connect.NewError(connect.CodeInvalidArgument, "limit must be a positive number")
		}
		limit = n
	}
	versions, err := s.layouts.Versions(r.Context(), limit)
	if err != nil {
		return nil, err
	}
	return versionsResponse{Versions: versions}, nil
}

type rollbackRequest struct {
	Version int `json:"version"`
}

func (s *LayoutServer) rollback(_ http.ResponseWriter, r *http.Request) (any, error) {
	var req rollbackRequest
	if err := decode(r, &req); err != nil {
		return nil, err
	}
	return s.layouts.Rollback(r.Context(), req.Version)
}

// decode reads a JSON body, refusing unknown fields so a misspelt brand variable is
// reported instead of silently dropped.
func decode(r *http.Request, into any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return connect.NewError(connect.CodeInvalidArgument, fmt.Sprintf("invalid request body: %v", err)).WithCause(err)
	}
	return nil
}

type errorBody struct {
	Code     string               `json:"code"`
	Message  string               `json:"message"`
	Problems []templating.Problem `json:"problems,omitempty"`
}

var httpStatusOf = map[connect.Code]int{
	connect.CodeInvalidArgument:    http.StatusBadRequest,
	connect.CodeFailedPrecondition: http.StatusPreconditionFailed,
	connect.CodeNotFound:           http.StatusNotFound,
	connect.CodeAborted:            http.StatusConflict,
	connect.CodePermissionDenied:   http.StatusForbidden,
	connect.CodeUnauthenticated:    http.StatusUnauthorized,
	connect.CodeUnavailable:        http.StatusServiceUnavailable,
	connect.CodeAlreadyExists:      http.StatusConflict,
	connect.CodeResourceExhausted:  http.StatusTooManyRequests,
	connect.CodeDeadlineExceeded:   http.StatusGatewayTimeout,
	connect.CodeUnimplemented:      http.StatusNotImplemented,
	connect.CodeCanceled:           499,
	connect.CodeInternal:           http.StatusInternalServerError,
	connect.CodeUnknown:            http.StatusInternalServerError,
	connect.CodeDataLoss:           http.StatusInternalServerError,
	connect.CodeOutOfRange:         http.StatusBadRequest,
}

func writeError(ctx context.Context, w http.ResponseWriter, err error) {
	body := errorBody{Code: "internal", Message: "internal error"}
	status := http.StatusInternalServerError
	var connectErr *connect.Error
	if errors.As(err, &connectErr) {
		body.Code = connectErr.Code().String()
		body.Message = connectErr.Message()
		if s, ok := httpStatusOf[connectErr.Code()]; ok {
			status = s
		}
	} else {
		util.Log(ctx).WithError(err).Error("email layout request failed")
	}
	var layoutErr *templating.LayoutError
	if errors.As(err, &layoutErr) {
		body.Problems = layoutErr.Problems
	}
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		status, body.Code, body.Message = http.StatusRequestEntityTooLarge, "invalid_argument", "request body too large"
	}
	writeJSON(w, status, body)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
