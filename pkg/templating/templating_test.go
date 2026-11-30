package templating_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antinvestor/service-notification/pkg/templating"
)

func TestRender_TrustedHTMLVariableIsSanitisedNotEscaped(t *testing.T) {
	const body = `<div>{{.report_html}}</div>`
	cases := []struct {
		name  string
		value any
		want  string
	}{
		{
			name:  "allowed formatting, headings, lists and tables render",
			value: `<h2>Score</h2><p><strong>82</strong> <em>good</em></p><ul><li>One</li></ul><table><tr><th colspan="2">A</th></tr><tr><td>1</td><td>2</td></tr></table>`,
			want:  `<div><h2>Score</h2><p><strong>82</strong> <em>good</em></p><ul><li>One</li></ul><table><tr><th colspan="2">A</th></tr><tr><td>1</td><td>2</td></tr></table></div>`,
		},
		{
			name:  "script element and its content are removed",
			value: `<p>ok</p><script>alert(1)</script>`,
			want:  `<div><p>ok</p></div>`,
		},
		{
			name:  "event handler attributes are removed",
			value: `<p onclick="alert(1)" onmouseover="x()">hi</p>`,
			want:  `<div><p>hi</p></div>`,
		},
		{
			name:  "javascript link is dropped, text kept",
			value: `<a href="javascript:alert(1)">click</a>`,
			want:  `<div>click</div>`,
		},
		{
			name:  "https link kept and opened safely",
			value: `<a href="https://stawi.example/jobs?a=1&b=2">jobs</a>`,
			want:  `<div><a href="https://stawi.example/jobs?a=1&amp;b=2" rel="noreferrer noopener" target="_blank">jobs</a></div>`,
		},
		{
			name:  "mailto link kept",
			value: `<a href="mailto:help@stawi.example">help</a>`,
			want:  `<div><a href="mailto:help@stawi.example">help</a></div>`,
		},
		{
			name:  "relative and data links are dropped",
			value: `<a href="/x">rel</a><a href="data:text/html,<b>x</b>">data</a>`,
			want:  `<div>reldata</div>`,
		},
		{
			name:  "disallowed style, class and style element are removed",
			value: `<p style="position:fixed" class="big">t</p><style>p{}</style>`,
			want:  `<div><p>t</p></div>`,
		},
		{
			name:  "iframe, image and form elements are removed",
			value: `<iframe src="https://evil"></iframe><img src="https://evil/x.png" onerror="x()"><form><input name="p"></form>ok`,
			want:  `<div>ok</div>`,
		},
		{
			name:  "full document keeps only body content",
			value: `<html><head><title>Report</title><style>.a{}</style><meta charset="utf-8"></head><body><h1>Report</h1></body></html>`,
			want:  `<div><h1>Report</h1></div>`,
		},
		{
			name:  "nested and malformed markup loses unsafe parts (tags are not rebalanced)",
			value: `<p><b><i>deep<script>x</script></b><scr<script>ipt>alert(1)</p><a href="jav&#x09;ascript:alert(1)">t</a>`,
			want:  `<div><p><b><i>deep</b>ipt&gt;alert(1)</p>t</div>`,
		},
		{
			name:  "plain text with special characters is escaped",
			value: `Tom & Jerry <3`,
			want:  `<div>Tom &amp; Jerry &lt;3</div>`,
		},
		{
			name:  "non-string value is rendered as text",
			value: 42,
			want:  `<div>42</div>`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := templating.Render(templating.HTMLBodyType, body, map[string]any{"report_html": tc.value})
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestRender_OnlyTrustedHTMLKeysBypassEscaping(t *testing.T) {
	payload := map[string]any{
		"company":     `<b>Acme</b>`,
		"report_html": `<b>Acme</b>`,
		"html":        `<b>Acme</b>`,
		"htmlish":     `<b>Acme</b>`,
		"nested":      map[string]any{"inner_html": `<b>Acme</b>`},
	}
	got, err := templating.Render(templating.HTMLBodyType,
		`{{.company}}|{{.report_html}}|{{.html}}|{{.htmlish}}|{{.nested.inner_html}}`, payload)
	require.NoError(t, err)
	require.Equal(t, `&lt;b&gt;Acme&lt;/b&gt;|<b>Acme</b>|&lt;b&gt;Acme&lt;/b&gt;|&lt;b&gt;Acme&lt;/b&gt;|&lt;b&gt;Acme&lt;/b&gt;`, got)

	// The caller's payload is not modified.
	require.Equal(t, `<b>Acme</b>`, payload["report_html"])
}

func TestRender_TrustedHTMLInAttributeIsStillEscaped(t *testing.T) {
	got, err := templating.Render(templating.HTMLBodyType, `<p title="{{.report_html}}">x</p>`,
		map[string]any{"report_html": `<b>"q"</b>`})
	require.NoError(t, err)
	require.Equal(t, `<p title="&#34;q&#34;">x</p>`, got)
}

func TestRender_EmptyOrMissingTrustedHTMLIsFalsy(t *testing.T) {
	const body = `{{if .report_html}}<div>{{.report_html}}</div>{{else}}none{{end}}`
	for name, payload := range map[string]map[string]any{
		"missing": {},
		"nil":     {"report_html": nil},
		"empty":   {"report_html": ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := templating.Render(templating.HTMLBodyType, body, payload)
			require.NoError(t, err)
			require.Equal(t, "none", got)
		})
	}
}

func TestRender_TextAndSubjectIgnoreTrustedHTMLSuffix(t *testing.T) {
	for _, bodyType := range []string{"text", "subject", "email", "sms"} {
		t.Run(bodyType, func(t *testing.T) {
			got, err := templating.Render(bodyType, `{{.report_html}} {{.company}}`,
				map[string]any{"report_html": `<script>x</script>`, "company": `A & "B"`})
			require.NoError(t, err)
			require.Equal(t, `<script>x</script> A & "B"`, got)
		})
	}
}

func TestCheckHTML(t *testing.T) {
	cases := []struct {
		name    string
		body    string
		wantErr bool
	}{
		{name: "valid with variables", body: `<p>{{.a}}</p><a href="{{.url}}">x</a><div>{{.report_html}}</div>`},
		{name: "missing variables are fine", body: `{{if .x}}<b>{{.x}}</b>{{end}}`},
		{name: "unclosed attribute", body: `<a href="{{.url}}>x</a>`, wantErr: true},
		{name: "parse error", body: `<p>{{.a</p>`, wantErr: true},
		{name: "branches end in different contexts", body: `<a {{if .x}}href="{{end}}">x</a>`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := templating.CheckHTML(tc.body)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestRender_TrustedHTMLKeepsOnlyAllowlistedInlineStyles(t *testing.T) {
	render := func(t *testing.T, style string) string {
		t.Helper()
		got, err := templating.Render(templating.HTMLBodyType, `{{.report_html}}`,
			map[string]any{"report_html": `<td style="` + style + `">x</td>`})
		require.NoError(t, err)
		return got
	}

	kept := []struct{ in, want string }{
		{in: "color:#0f172a;font-size:13px;margin:0 0 12px 0", want: "color: #0f172a; font-size: 13px; margin: 0 0 12px 0"},
		{in: "border:1px solid #e2e8f0;padding:10px;text-align:center;width:20%", want: "border: 1px solid #e2e8f0; padding: 10px; text-align: center; width: 20%"},
		{in: "background-color:rgb(248,250,252);font-weight:700;line-height:1.45", want: "background-color: rgb(248,250,252); font-weight: 700; line-height: 1.45"},
	}
	for _, tc := range kept {
		t.Run("kept "+tc.in, func(t *testing.T) {
			require.Equal(t, `<td style="`+tc.want+`">x</td>`, render(t, tc.in))
		})
	}

	dropped := []string{
		"background-color:url(https://evil/x.png)",
		"width:expression(alert(1))",
		"position:fixed",
		"color:red",
		"border:1px dashed #000",
		"background-image:url(x)",
		"font-size:9999px",
	}
	for _, style := range dropped {
		t.Run("dropped "+style, func(t *testing.T) {
			require.Equal(t, `<td>x</td>`, render(t, style))
		})
	}

	t.Run("disallowed declarations are dropped, allowed ones kept", func(t *testing.T) {
		require.Equal(t, `<td style="color: #fff">x</td>`, render(t, "position:fixed;color:#fff;background-image:url(x)"))
	})
}
