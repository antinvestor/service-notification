package queue

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/antinvestor/service-notification/apps/integrations/whatsapp/config"
	"github.com/antinvestor/service-notification/apps/integrations/whatsapp/service/client"
	"github.com/antinvestor/service-notification/apps/integrations/whatsapp/service/internal/testsupport"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"
)

// fakeGraph is a stand-in for the Meta Graph API messages endpoint.
type fakeGraph struct {
	mu     sync.Mutex
	bodies []map[string]any
	paths  []string
	status int
	reply  string
}

func (g *fakeGraph) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	g.mu.Lock()
	g.bodies = append(g.bodies, body)
	g.paths = append(g.paths, r.URL.Path)
	status, reply := g.status, g.reply
	g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(reply))
}

func (g *fakeGraph) last(t *testing.T) map[string]any {
	t.Helper()
	g.mu.Lock()
	defer g.mu.Unlock()
	require.NotEmpty(t, g.bodies)
	return g.bodies[len(g.bodies)-1]
}

// newE2EWorker wires the real worker and client against a fake Graph API and a profile
// stub that knows one unlinked contact.
func newE2EWorker(t *testing.T, graph *fakeGraph) (*messageToSend, *recordingEmitter, string) {
	t.Helper()
	srv := httptest.NewServer(graph)
	t.Cleanup(srv.Close)

	profiles := &testsupport.ProfileStub{}
	contactID := profiles.SeedContact("+254712345678")

	settings := &testsupport.SettingsStub{Values: map[string]string{"route-wa": `{"access_token":"tok","phone_number_id":"555"}`}}
	cfg := &config.WhatsAppConfig{SettingsIntegrationName: "WhatsApp", SettingsIntegrationID: "x",
		GraphAPIURL: srv.URL, GraphAPIVersion: "v21.0", RequestTimeoutSeconds: 5}
	cli := client.NewClient(cfg, testsupport.NewProfileClient(t, profiles), testsupport.NewSettingsClient(t, settings))
	emitter := &recordingEmitter{}
	return NewMessageToSend(emitter, cli).(*messageToSend), emitter, contactID
}

func TestSendToUnlinkedContactEndToEnd(t *testing.T) {
	t.Parallel()

	interactive := map[string]any{"type": "button", "body": "Get alerts on WhatsApp?",
		"buttons": []any{map[string]any{"id": "alerts.on", "title": "Yes"}, map[string]any{"id": "alerts.off", "title": "No"}}}

	tests := []struct {
		name    string
		payload map[string]any
		extras  map[string]any
		lang    string
		check   func(t *testing.T, body map[string]any)
	}{
		{name: "text", check: func(t *testing.T, body map[string]any) {
			require.Equal(t, "text", body["type"])
			require.Equal(t, "Reply 1 for jobs", body["text"].(map[string]any)["body"])
		}},
		{name: "interactive buttons", payload: map[string]any{client.PayloadKeyInteractive: interactive},
			check: func(t *testing.T, body map[string]any) {
				require.Equal(t, "interactive", body["type"])
				in := body["interactive"].(map[string]any)
				require.Equal(t, "button", in["type"])
				btns := in["action"].(map[string]any)["buttons"].([]any)
				require.Equal(t, "alerts.off", btns[1].(map[string]any)["reply"].(map[string]any)["id"])
			}},
		{name: "template in swahili", lang: "sw",
			payload: map[string]any{"count": "4"},
			extras:  map[string]any{client.ExtraKeyTemplate: `{"name":"stawi_job_matches","languages":{"en":"en","sw":"sw"},"params":["count"]}`},
			check: func(t *testing.T, body map[string]any) {
				require.Equal(t, "template", body["type"])
				tmpl := body["template"].(map[string]any)
				require.Equal(t, "stawi_job_matches", tmpl["name"])
				require.Equal(t, "sw", tmpl["language"].(map[string]any)["code"])
			}},
		{name: "english-only template for a swahili contact", lang: "sw",
			payload: map[string]any{"count": "4"},
			extras:  map[string]any{client.ExtraKeyTemplate: `{"name":"stawi_job_matches","language":"en","languages":{"en":"en"},"params":["count"]}`},
			check: func(t *testing.T, body map[string]any) {
				require.Equal(t, "template", body["type"])
				tmpl := body["template"].(map[string]any)
				require.Equal(t, "stawi_job_matches", tmpl["name"])
				require.Equal(t, "en", tmpl["language"].(map[string]any)["code"])
			}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			graph := &fakeGraph{status: http.StatusOK, reply: `{"messages":[{"id":"wamid.E2E"}],"contacts":[{"wa_id":"254712345678"}]}`}
			worker, emitter, contactID := newE2EWorker(t, graph)

			// Addressed by contact id only, as the core sends it for a contact that is not
			// linked to any profile: the worker resolves the number through profile.
			n := &notificationv1.Notification{
				Id:        "notif-e2e",
				Recipient: &commonv1.ContactLink{ContactId: contactID},
				Data:      "Reply 1 for jobs",
				Language:  tt.lang,
				Type:      "whatsapp",
			}
			if tt.payload != nil {
				n.Payload, _ = structpb.NewStruct(tt.payload)
			}
			if tt.extras != nil {
				n.Extras, _ = structpb.NewStruct(tt.extras)
			}

			require.NoError(t, worker.Handle(context.Background(), headers, encoded(t, n)))

			body := graph.last(t)
			require.Equal(t, "254712345678", body["to"], "the number comes from profile, not the notification")
			require.Equal(t, "whatsapp", body["messaging_product"])
			tt.check(t, body)

			update := emitter.last(t)
			require.Equal(t, "wamid.E2E", update.GetExternalId())
			require.Equal(t, commonv1.STATUS_QUEUED, update.GetStatus())
		})
	}
}

func TestHandleMarketingOptOutIsFinal(t *testing.T) {
	t.Parallel()
	worker, emitter := newWorker(t, http.StatusBadRequest, `{"error":{"message":"User has stopped marketing messages","code":131050}}`)

	require.NoError(t, worker.Handle(context.Background(), headers, encoded(t, sampleNotification())), "no redelivery")

	update := emitter.last(t)
	require.Equal(t, commonv1.STATUS_FAILED, update.GetStatus())
	extras := update.GetExtras().AsMap()
	require.Equal(t, true, extras["marketing_opt_out"])
	_, hasFallback := extras["fallback_channel"]
	require.False(t, hasFallback, "no fallback channel after a marketing opt-out")
}
