package trustage

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestWithEndpointReplacesPlaceholder(t *testing.T) {
	t.Parallel()
	out, err := withEndpoint(fstest.MapFS{"a.json": {Data: []byte(`{"url":"${SERVICE_ENDPOINT}/x"}`)}}, "http://svc.ns.svc:80")
	require.NoError(t, err)
	entries, err := fs.ReadDir(out, ".")
	require.NoError(t, err)
	require.Len(t, entries, 1)
	raw, err := fs.ReadFile(out, "a.json")
	require.NoError(t, err)
	require.JSONEq(t, `{"url":"http://svc.ns.svc:80/x"}`, string(raw))
}

// The shipped retention workflow fires hourly and calls the internal endpoint as a
// service (http.request with auth mode service), on this service's own endpoint.
func TestRetentionWorkflowShape(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "apps", "default", "workflows", "notification_retention.json"))
	require.NoError(t, err)

	var wf struct {
		Name      string `json:"name"`
		Schedules []struct {
			Cron string `json:"cron_expr"`
		} `json:"schedules"`
		Steps []struct {
			Call struct {
				Action string         `json:"action"`
				Input  map[string]any `json:"input"`
			} `json:"call"`
		} `json:"steps"`
	}
	require.NoError(t, json.Unmarshal(raw, &wf))
	require.Equal(t, "notification_retention", wf.Name)
	require.Len(t, wf.Schedules, 1)
	require.Equal(t, "0 * * * *", wf.Schedules[0].Cron)
	require.Len(t, wf.Steps, 1)
	require.Equal(t, "http.request", wf.Steps[0].Call.Action)
	require.Equal(t, EndpointPlaceholder+"/internal/retention/run", wf.Steps[0].Call.Input["url"])
	require.Equal(t, "POST", wf.Steps[0].Call.Input["method"])
	require.Equal(t, map[string]any{"mode": "service"}, wf.Steps[0].Call.Input["auth"])
}
