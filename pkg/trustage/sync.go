// Package trustage registers this service's scheduled workflows with the
// platform scheduler, as service-fintech does. Scheduled work never runs on a timer inside a service:
// trustage fires each schedule and calls the service's job RPC.
package trustage

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/antinvestor/common/v3"
	"github.com/antinvestor/common/v3/connection"
	"github.com/antinvestor/common/v3/servicecatalog"
	"github.com/antinvestor/service-trustage/client/workflows"
	"github.com/antinvestor/service-trustage/gen/go/workflow/v1/workflowv1connect"
)

// StepName is the setup step that registers a service's workflows.
const StepName = "workflows"

// DefaultURL is where trustage runs in the platform cluster. A secure setup
// with no TRUSTAGE_URL or TRUSTAGE_SERVICE_URI uses it, or trustage's path on
// the platform gateway (OAUTH2_AUDIENCE_BASE_URL) when there is one, so
// registering the schedules needs no per-service configuration.
const DefaultURL = "http://service-trustage.trustage.svc:80"

// gatewayPath is trustage's path on the platform gateway.
const gatewayPath = "/trustage"

// EndpointPlaceholder stands, in a shipped workflow, for the base URL of the
// service the workflow belongs to. Setup replaces it before registering, so a
// workflow names its own service and trustage needs nothing configured for it.
const EndpointPlaceholder = "${SERVICE_ENDPOINT}"

// serviceAccountNamespaceFile is where Kubernetes tells a pod its namespace.
const serviceAccountNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

// defaultNamespace is the notification service's namespace when the pod's own is
// unknown.
const defaultNamespace = "notifications"

// SelfEndpoint is the base URL trustage calls this service on:
// TRUSTAGE_CALLBACK_ENDPOINT when set; else the service's own OAuth2 resource
// audience (OAUTH2_RESOURCE_AUDIENCE), which on the platform gateway is the
// URL the service is served at, e.g. https://api.stawi.org/loans; else, in a
// cluster, http://<service>.<namespace>.svc:80 with the pod's namespace.
func SelfEndpoint(service string) string {
	if override := strings.TrimSpace(os.Getenv("TRUSTAGE_CALLBACK_ENDPOINT")); override != "" {
		return strings.TrimRight(override, "/")
	}
	if audience := strings.TrimSpace(os.Getenv("OAUTH2_RESOURCE_AUDIENCE")); strings.HasPrefix(audience, "https://") ||
		strings.HasPrefix(audience, "http://") {
		return strings.TrimRight(audience, "/")
	}
	namespace := defaultNamespace
	if raw, err := os.ReadFile(serviceAccountNamespaceFile); err == nil && strings.TrimSpace(string(raw)) != "" {
		namespace = strings.TrimSpace(string(raw))
	}
	return "http://" + service + "." + namespace + ".svc:80"
}

// SyncWorkflows creates or updates every workflow definition in the image's
// workflows directory (TRUSTAGE_WORKFLOWS_DIR, default /workflows), with
// EndpointPlaceholder replaced by this service's own endpoint (SelfEndpoint of
// service, its Kubernetes service name). It runs in the setup job only. A
// service whose correctness depends on its schedules passes required=true so
// a deploy without them fails instead of shipping a service whose periodic
// work never runs.
func SyncWorkflows(ctx context.Context, cfg any, service string, required bool) error {
	trustageURL := os.Getenv("TRUSTAGE_URL")
	if trustageURL == "" {
		trustageURL = os.Getenv("TRUSTAGE_SERVICE_URI")
	}
	if trustageURL == "" {
		if !required {
			// Local development without trustage: nothing to register.
			return nil
		}
		trustageURL = DefaultURL
		if base := strings.TrimRight(strings.TrimSpace(os.Getenv("OAUTH2_AUDIENCE_BASE_URL")), "/"); base != "" {
			trustageURL = base + gatewayPath
		}
	}
	dir := os.Getenv("TRUSTAGE_WORKFLOWS_DIR")
	if dir == "" {
		dir = "/workflows"
	}
	cli, err := connection.NewServiceClient(ctx, cfg, common.ServiceTarget{
		Endpoint:  trustageURL,
		ServiceID: servicecatalog.ServiceTrustage,
	}, workflowv1connect.NewWorkflowServiceClient)
	if err != nil {
		return fmt.Errorf("trustage workflow client: %w", err)
	}
	fsys, err := withEndpoint(os.DirFS(dir), SelfEndpoint(service))
	if err != nil {
		return fmt.Errorf("read trustage workflows from %s: %w", dir, err)
	}
	if err = workflows.SyncFromFS(ctx, cli, fsys); err != nil {
		return fmt.Errorf("sync trustage workflows from %s: %w", dir, err)
	}
	return nil
}

// withEndpoint copies the workflow files of fsys with EndpointPlaceholder
// replaced by endpoint.
func withEndpoint(fsys fs.FS, endpoint string) (fs.FS, error) {
	out := &memFS{files: map[string][]byte{}}
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		raw, readErr := fs.ReadFile(fsys, path)
		if readErr != nil {
			return readErr
		}
		out.files[path] = []byte(strings.ReplaceAll(string(raw), EndpointPlaceholder, endpoint))
		return nil
	})
	return out, err
}

// memFS is a flat in-memory file system: the root directory and its files. It offers
// what the workflow loader uses (listing the root, reading a file).
type memFS struct {
	files map[string][]byte
}

func (m *memFS) Open(name string) (fs.File, error) {
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
}

func (m *memFS) ReadFile(name string) ([]byte, error) {
	raw, ok := m.files[name]
	if !ok {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return append([]byte(nil), raw...), nil
}

func (m *memFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name != "." {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	names := make([]string, 0, len(m.files))
	for n := range m.files {
		names = append(names, n)
	}
	sort.Strings(names)
	entries := make([]fs.DirEntry, 0, len(names))
	for _, n := range names {
		entries = append(entries, fs.FileInfoToDirEntry(memInfo{name: n, size: int64(len(m.files[n]))}))
	}
	return entries, nil
}

type memInfo struct {
	name string
	size int64
}

func (i memInfo) Name() string       { return i.name }
func (i memInfo) Size() int64        { return i.size }
func (i memInfo) Mode() fs.FileMode  { return 0o444 }
func (i memInfo) ModTime() time.Time { return time.Time{} }
func (i memInfo) IsDir() bool        { return false }
func (i memInfo) Sys() any           { return nil }
