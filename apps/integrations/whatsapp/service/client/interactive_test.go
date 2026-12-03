package client

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"
)

func buttons(n int) []any {
	out := make([]any, 0, n)
	for i := range n {
		out = append(out, map[string]any{"id": "b" + string(rune('a'+i)), "title": "Option " + string(rune('A'+i))})
	}
	return out
}

func rows(prefix string, n int) []any {
	out := make([]any, 0, n)
	for i := range n {
		out = append(out, map[string]any{"id": prefix + string(rune('a'+i)), "title": "Row " + string(rune('A'+i))})
	}
	return out
}

func TestBuildInteractive(t *testing.T) {
	t.Parallel()

	long := func(n int) string { return strings.Repeat("x", n) }

	tests := []struct {
		name    string
		spec    map[string]any
		wantErr string
		check   func(t *testing.T, out map[string]any)
	}{
		{name: "button message", spec: map[string]any{"type": "button", "header": "Stawi", "body": "Choose", "footer": "Reply STOP to stop",
			"buttons": []any{map[string]any{"id": "menu.search", "title": "Search jobs"}, map[string]any{"id": "menu.help", "title": "Help"}}},
			check: func(t *testing.T, out map[string]any) {
				require.Equal(t, "button", out["type"])
				require.Equal(t, map[string]any{"type": "text", "text": "Stawi"}, out["header"])
				require.Equal(t, map[string]any{"text": "Choose"}, out["body"])
				require.Equal(t, map[string]any{"text": "Reply STOP to stop"}, out["footer"])
				btns := out["action"].(map[string]any)["buttons"].([]any)
				require.Len(t, btns, 2)
				require.Equal(t, map[string]any{"type": "reply", "reply": map[string]any{"id": "menu.search", "title": "Search jobs"}}, btns[0])
			}},
		{name: "long button title is truncated", spec: map[string]any{"type": "button", "body": "b",
			"buttons": []any{map[string]any{"id": "x", "title": "Search for jobs near me today"}}},
			check: func(t *testing.T, out map[string]any) {
				title := out["action"].(map[string]any)["buttons"].([]any)[0].(map[string]any)["reply"].(map[string]any)["title"].(string)
				require.Equal(t, "Search for jobs…", title, "cut at a word boundary")
			}},
		{name: "long header and footer are truncated", spec: map[string]any{"type": "button", "body": "b", "header": long(80), "footer": long(70),
			"buttons": buttons(1)},
			check: func(t *testing.T, out map[string]any) {
				require.Len(t, []rune(out["header"].(map[string]any)["text"].(string)), 60)
				require.Len(t, []rune(out["footer"].(map[string]any)["text"].(string)), 60)
			}},
		{name: "list message", spec: map[string]any{"type": "list", "body": "Menu", "button": "Menu",
			"sections": []any{map[string]any{"rows": []any{
				map[string]any{"id": "menu.search", "title": "Search jobs", "description": "Find work near you"},
				map[string]any{"id": "menu.matches", "title": "My matches"},
			}}}},
			check: func(t *testing.T, out map[string]any) {
				require.Equal(t, "list", out["type"])
				action := out["action"].(map[string]any)
				require.Equal(t, "Menu", action["button"])
				section := action["sections"].([]any)[0].(map[string]any)
				require.NotContains(t, section, "title")
				r := section["rows"].([]any)
				require.Equal(t, map[string]any{"id": "menu.search", "title": "Search jobs", "description": "Find work near you"}, r[0])
				require.Equal(t, map[string]any{"id": "menu.matches", "title": "My matches"}, r[1])
			}},
		{name: "list row title and description truncated", spec: map[string]any{"type": "list", "body": "b", "button": "Open the menu please now",
			"sections": []any{map[string]any{"title": long(30), "rows": []any{map[string]any{"id": "r", "title": long(30), "description": long(100)}}}}},
			check: func(t *testing.T, out map[string]any) {
				action := out["action"].(map[string]any)
				require.Equal(t, "Open the menu…", action["button"])
				section := action["sections"].([]any)[0].(map[string]any)
				require.Len(t, []rune(section["title"].(string)), 24)
				row := section["rows"].([]any)[0].(map[string]any)
				require.Len(t, []rune(row["title"].(string)), 24)
				require.Len(t, []rune(row["description"].(string)), 72)
			}},
		{name: "ten rows across sections", spec: map[string]any{"type": "list", "body": "b", "button": "Menu",
			"sections": []any{map[string]any{"title": "A", "rows": rows("a", 6)}, map[string]any{"title": "B", "rows": rows("b", 4)}}},
			check: func(t *testing.T, out map[string]any) {
				require.Len(t, out["action"].(map[string]any)["sections"].([]any), 2)
			}},
		{name: "type is case-insensitive", spec: map[string]any{"type": "BUTTON", "body": "b", "buttons": buttons(1)},
			check: func(t *testing.T, out map[string]any) { require.Equal(t, "button", out["type"]) }},

		{name: "four buttons", spec: map[string]any{"type": "button", "body": "b", "buttons": buttons(4)}, wantErr: "1 to 3 buttons"},
		{name: "no buttons", spec: map[string]any{"type": "button", "body": "b"}, wantErr: "1 to 3 buttons"},
		{name: "missing body", spec: map[string]any{"type": "button", "buttons": buttons(1)}, wantErr: "body is required"},
		{name: "body too long", spec: map[string]any{"type": "button", "body": long(1025), "buttons": buttons(1)}, wantErr: "longer than 1024"},
		{name: "button without id", spec: map[string]any{"type": "button", "body": "b",
			"buttons": []any{map[string]any{"title": "x"}}}, wantErr: "id is required"},
		{name: "button id too long", spec: map[string]any{"type": "button", "body": "b",
			"buttons": []any{map[string]any{"id": long(257), "title": "x"}}}, wantErr: "longer than 256"},
		{name: "duplicate button ids", spec: map[string]any{"type": "button", "body": "b",
			"buttons": []any{map[string]any{"id": "a", "title": "x"}, map[string]any{"id": "a", "title": "y"}}}, wantErr: "duplicate id"},
		{name: "titles equal after truncation", spec: map[string]any{"type": "button", "body": "b",
			"buttons": []any{map[string]any{"id": "a", "title": long(25) + "1"}, map[string]any{"id": "b", "title": long(25) + "2"}}}, wantErr: "unique"},
		{name: "button without title", spec: map[string]any{"type": "button", "body": "b",
			"buttons": []any{map[string]any{"id": "a", "title": "  "}}}, wantErr: "no title"},
		{name: "eleven rows", spec: map[string]any{"type": "list", "body": "b", "button": "Menu",
			"sections": []any{map[string]any{"title": "A", "rows": rows("a", 6)}, map[string]any{"title": "B", "rows": rows("b", 5)}}}, wantErr: "at most 10 rows"},
		{name: "list without button label", spec: map[string]any{"type": "list", "body": "b",
			"sections": []any{map[string]any{"rows": rows("a", 1)}}}, wantErr: "button label"},
		{name: "list without sections", spec: map[string]any{"type": "list", "body": "b", "button": "Menu"}, wantErr: "1 to 10 sections"},
		{name: "empty section", spec: map[string]any{"type": "list", "body": "b", "button": "Menu",
			"sections": []any{map[string]any{"rows": []any{}}}}, wantErr: "no rows"},
		{name: "several sections need titles", spec: map[string]any{"type": "list", "body": "b", "button": "Menu",
			"sections": []any{map[string]any{"rows": rows("a", 1)}, map[string]any{"title": "B", "rows": rows("b", 1)}}}, wantErr: "needs a title"},
		{name: "row id too long", spec: map[string]any{"type": "list", "body": "b", "button": "Menu",
			"sections": []any{map[string]any{"rows": []any{map[string]any{"id": long(201), "title": "t"}}}}}, wantErr: "longer than 200"},
		{name: "duplicate row ids across sections", spec: map[string]any{"type": "list", "body": "b", "button": "Menu",
			"sections": []any{map[string]any{"title": "A", "rows": rows("a", 1)}, map[string]any{"title": "B", "rows": rows("a", 1)}}}, wantErr: "duplicate id"},
		{name: "unknown type", spec: map[string]any{"type": "carousel", "body": "b"}, wantErr: "unknown type"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			spec, present, err := parseInteractive(map[string]any{PayloadKeyInteractive: tt.spec})
			require.True(t, present)
			require.NoError(t, err)
			out, err := buildInteractive(spec)
			if tt.wantErr != "" {
				require.ErrorIs(t, err, errInvalidInteractive)
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			tt.check(t, out)
		})
	}
}

func TestParseInteractive(t *testing.T) {
	t.Parallel()

	_, present, err := parseInteractive(map[string]any{})
	require.False(t, present)
	require.NoError(t, err)

	_, present, _ = parseInteractive(map[string]any{PayloadKeyInteractive: "  "})
	require.False(t, present, "an empty string is no spec")

	spec, present, err := parseInteractive(map[string]any{PayloadKeyInteractive: `{"type":"button","body":"b","buttons":[{"id":"a","title":"A"}]}`})
	require.True(t, present)
	require.NoError(t, err, "a JSON string is accepted")
	require.Equal(t, "button", spec.Type)

	_, present, err = parseInteractive(map[string]any{PayloadKeyInteractive: `{"type":`})
	require.True(t, present)
	require.ErrorIs(t, err, errInvalidInteractive)

	_, present, err = parseInteractive(map[string]any{PayloadKeyInteractive: float64(3)})
	require.True(t, present)
	require.ErrorIs(t, err, errInvalidInteractive)
}

func TestSendInteractive(t *testing.T) {
	t.Parallel()

	valid := map[string]any{"type": "list", "body": "Karibu! Choose:", "button": "Menu",
		"sections": []any{map[string]any{"rows": []any{map[string]any{"id": "menu.search", "title": "Search jobs"}}}}}

	tests := []struct {
		name      string
		payload   map[string]any
		data      string
		template  bool
		wantType  string
		wantText  string
		wantError string
	}{
		{name: "valid spec is sent interactive", payload: map[string]any{PayloadKeyInteractive: valid}, data: "1 Search jobs", wantType: "interactive"},
		{name: "invalid spec falls back to the text body", data: "1 Search jobs\n2 Help", wantType: "text", wantText: "1 Search jobs\n2 Help",
			payload: map[string]any{PayloadKeyInteractive: map[string]any{"type": "button", "body": "b", "buttons": buttons(5)}}},
		{name: "unparseable spec falls back to the text body", data: "menu", wantType: "text", wantText: "menu",
			payload: map[string]any{PayloadKeyInteractive: "{broken"}},
		{name: "invalid spec without text fails", payload: map[string]any{PayloadKeyInteractive: "{broken"}, wantError: "no message body"},
		{name: "valid spec without text is still sent", payload: map[string]any{PayloadKeyInteractive: valid}, wantType: "interactive"},
		{name: "a template wins over the spec", payload: map[string]any{PayloadKeyInteractive: valid}, template: true, wantType: "template"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			graph := &graphStub{status: http.StatusOK, body: acceptedResponse}
			cli := newTestClient(t, graph)

			n := textNotification(tt.data)
			payload, err := structpb.NewStruct(tt.payload)
			require.NoError(t, err)
			n.Payload = payload
			if tt.template {
				n.Extras, _ = structpb.NewStruct(map[string]any{ExtraKeyTemplate: `{"name":"menu"}`})
			}

			_, err = cli.Send(context.Background(), headersFor("route-wa"), n)
			if tt.wantError != "" {
				require.ErrorContains(t, err, tt.wantError)
				require.Empty(t, graph.requests)
				return
			}
			require.NoError(t, err)
			body := graph.last(t).body
			require.Equal(t, tt.wantType, body["type"])
			switch tt.wantType {
			case "text":
				require.Equal(t, tt.wantText, body["text"].(map[string]any)["body"])
			case "interactive":
				interactive := body["interactive"].(map[string]any)
				require.Equal(t, "list", interactive["type"])
				require.Equal(t, "Karibu! Choose:", interactive["body"].(map[string]any)["text"])
			}
		})
	}
}

func TestTruncateRunes(t *testing.T) {
	t.Parallel()
	require.Equal(t, "abc", truncateRunes("abc", 3, ellipsis))
	require.Equal(t, "ab…", truncateRunes("abcd", 3, ellipsis))
	require.Equal(t, "Supercalifragilisti…", truncateRunes("Supercalifragilisticexpialidocious", 20, ellipsis), "a long word is cut")
	require.Equal(t, "Habari ya…", truncateRunes("Habari ya asubuhi", 10, ellipsis), "trailing space trimmed before the ellipsis")
	require.Equal(t, "ñññ", truncateRunes("ññññ", 3, ""), "counts characters, not bytes")
}
