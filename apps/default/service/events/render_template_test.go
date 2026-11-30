package events

import (
	"testing"

	"github.com/antinvestor/service-notification/apps/default/service/models"
	"github.com/pitabwire/frame/v3/data"
	"github.com/stretchr/testify/require"
)

func TestRenderTemplate_EscapesPayloadInHTMLBodyOnly(t *testing.T) {
	const htmlBody = `<p>You were invited to <b>{{.company}}</b>.</p>` +
		`<a href="{{.link}}" title="{{.company}}">Accept</a>`

	cases := []struct {
		name    string
		kind    string
		body    string
		payload data.JSONMap
		want    string
	}{
		{
			name:    "html: script tag in a value is escaped, author markup kept",
			kind:    models.MessageBodyHTMLKey,
			body:    htmlBody,
			payload: data.JSONMap{"company": "<script>alert(1)</script>", "link": "https://app.example.com/invite/1"},
			want: `<p>You were invited to <b>&lt;script&gt;alert(1)&lt;/script&gt;</b>.</p>` +
				`<a href="https://app.example.com/invite/1" title="&lt;script&gt;alert(1)&lt;/script&gt;">Accept</a>`,
		},
		{
			name:    "html: injected anchor in a value is escaped",
			kind:    models.MessageBodyHTMLKey,
			body:    `<p>{{.company}}</p>`,
			payload: data.JSONMap{"company": `<a href="https://evil">Acme</a>`},
			want:    `<p>&lt;a href=&#34;https://evil&#34;&gt;Acme&lt;/a&gt;</p>`,
		},
		{
			name:    "html: quotes and ampersands are escaped in text and attributes",
			kind:    models.MessageBodyHTMLKey,
			body:    `<p title="{{.company}}">{{.company}}</p>`,
			payload: data.JSONMap{"company": `Tom & "Jerry's"`},
			want:    `<p title="Tom &amp; &#34;Jerry&#39;s&#34;">Tom &amp; &#34;Jerry&#39;s&#34;</p>`,
		},
		{
			name:    "html: javascript URL in href is neutralised",
			kind:    models.MessageBodyHTMLKey,
			body:    `<a href="{{.link}}">Accept</a>`,
			payload: data.JSONMap{"link": "javascript:alert(document.cookie)"},
			want:    `<a href="#ZgotmplZ">Accept</a>`,
		},
		{
			name:    "html: safe URL keeps its query, special characters are escaped",
			kind:    models.MessageBodyHTMLKey,
			body:    `<a href="{{.link}}">Accept</a>`,
			payload: data.JSONMap{"link": `https://app.example.com/i?t=a b&x="1"`},
			want:    `<a href="https://app.example.com/i?t=a%20b&amp;x=%221%22">Accept</a>`,
		},
		{
			name:    "html: pre-escaped value is treated as plain text (escaped again)",
			kind:    models.MessageBodyHTMLKey,
			body:    `<p>{{.company}}</p>`,
			payload: data.JSONMap{"company": "Tom &amp; Jerry"},
			want:    `<p>Tom &amp;amp; Jerry</p>`,
		},
		{
			name:    "html: template without variables renders byte for byte",
			kind:    models.MessageBodyHTMLKey,
			body:    `<html><body style="margin:0"><h1>Hi</h1><a href="https://x.example/?a=1&amp;b=2">x</a></body></html>`,
			payload: data.JSONMap{},
			want:    `<html><body style="margin:0"><h1>Hi</h1><a href="https://x.example/?a=1&amp;b=2">x</a></body></html>`,
		},
		{
			name: "html: _html variable renders sanitised markup, other variables still escaped",
			kind: models.MessageBodyHTMLKey,
			body: `<p>Score {{.overall_score}}</p>{{if .report_html}}<hr/><div>{{.report_html}}</div>{{end}}`,
			payload: data.JSONMap{
				"overall_score": "<b>82</b>",
				"report_html":   `<h2>Strengths</h2><ul><li onclick="x()">Go</li></ul><script>steal()</script>`,
			},
			want: `<p>Score &lt;b&gt;82&lt;/b&gt;</p><hr/><div><h2>Strengths</h2><ul><li>Go</li></ul></div>`,
		},
		{
			name:    "text: values are not HTML-escaped",
			kind:    models.MessageBodyTextKey,
			body:    `Join {{.company}} at {{.link}}`,
			payload: data.JSONMap{"company": `Tom & "Jerry" <b>`, "link": "https://x.example/?a=1&b=2"},
			want:    `Join Tom & "Jerry" <b> at https://x.example/?a=1&b=2`,
		},
		{
			name:    "subject: values are not HTML-escaped",
			kind:    models.ExtraKeySubject,
			body:    `Invite to {{.company}}`,
			payload: data.JSONMap{"company": `Tom & "Jerry's"`},
			want:    `Invite to Tom & "Jerry's"`,
		},
		{
			name:    "email body: rendered as text, not HTML-escaped",
			kind:    models.RouteTypeEmailForm,
			body:    `<p>{{.company}}</p>`,
			payload: data.JSONMap{"company": "A & B"},
			want:    `<p>A & B</p>`,
		},
		{
			name:    "sms: values are not HTML-escaped",
			kind:    models.RouteTypeSMSForm,
			body:    `Code {{.code}} for {{.company}}`,
			payload: data.JSONMap{"code": "<1234>", "company": "A&B"},
			want:    `Code <1234> for A&B`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := renderTemplate(tc.kind, tc.body, tc.payload)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestRenderTemplate_ReportsErrors(t *testing.T) {
	cases := []struct {
		name string
		kind string
		body string
	}{
		{name: "html parse error", kind: models.MessageBodyHTMLKey, body: `<p>{{.x</p>`},
		{name: "html action left in an unclosed attribute", kind: models.MessageBodyHTMLKey, body: `<a href="{{.x}}>go</a>`},
		{name: "text parse error", kind: models.MessageBodyTextKey, body: `{{.x`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := renderTemplate(tc.kind, tc.body, data.JSONMap{"x": "v"})
			require.ErrorContains(t, err, "template "+tc.kind)
		})
	}
}
