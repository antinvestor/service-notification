package templating_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antinvestor/service-notification/pkg/templating"
)

// fast bounds every limit test: a refused render must stop early, not after
// rendering what it refuses.
const fast = 2 * time.Second

func requireFast(t *testing.T, start time.Time) {
	t.Helper()
	require.Less(t, time.Since(start), fast, "the render was not stopped early")
}

// doublingTemplates defines n templates that each call the next twice: 2^n calls
// that write nothing and never nest deeper than n.
func doublingTemplates(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `{{define "t%d"}}{{template "t%d"}}{{template "t%d"}}{{end}}`, i, i+1, i+1)
	}
	fmt.Fprintf(&b, `{{define "t%d"}}{{end}}{{template "t0"}}`, n)
	return b.String()
}

func TestRender_LimitsStopRunawayTemplates(t *testing.T) {
	list := make([]any, 100)
	for i := range list {
		list[i] = i
	}
	cases := []struct {
		name    string
		kind    string
		body    string
		payload map[string]any
		want    error
	}{
		{"range over a large integer", templating.HTMLBodyType, `{{range 5000000}}<p>x</p>{{end}}`, nil, templating.ErrTooManySteps},
		{"range that writes nothing", "text", `{{range 2000000000}}{{end}}`, nil, templating.ErrTooManySteps},
		{"range over a variable", "text", `{{$n := 2000000000}}{{range $n}}{{end}}`, nil, templating.ErrTooManySteps},
		{"nested ranges over payload lists", templating.HTMLBodyType,
			`{{range .a}}{{range $.a}}{{range $.a}}{{end}}{{end}}{{end}}`, map[string]any{"a": list}, templating.ErrTooManySteps},
		{"templates that call each other", "text", doublingTemplates(30), nil, templating.ErrTooManySteps},
		{"output within the step budget", templating.HTMLBodyType,
			`{{range 50000}}{{printf "%1000s" "x"}}{{end}}`, nil, templating.ErrOutputTooLarge},
		{"long subject", templating.SubjectKind, `{{range 100}}{{printf "%100s" "x"}}{{end}}`, nil, templating.ErrOutputTooLarge},
		{"printf width", "text", `{{printf "%999999999d" 1}}`, nil, templating.ErrFormatTooWide},
		{"printf star width", "text", `{{printf "%*d" 999999999 1}}`, nil, templating.ErrFormatTooWide},
		{"nested escaping", "text", `{{html (html (html (html .x)))}}`,
			map[string]any{"x": strings.Repeat("&", 100_000)}, templating.ErrFunctionInputTooLarge},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			_, err := templating.Render(tc.kind, tc.body, tc.payload)
			requireFast(t, start)
			require.ErrorIs(t, err, tc.want)
		})
	}
}

func TestRender_LimitsKeepOrdinaryTemplatesWorking(t *testing.T) {
	payload := map[string]any{
		"items": []any{"a", "b", "c"},
		"m":     map[string]any{"k1": "v1", "k2": "v2"},
		"name":  "Ann",
	}
	cases := []struct {
		name string
		kind string
		body string
		want string
	}{
		{"range over a list", templating.HTMLBodyType, `{{range .items}}<i>{{.}}</i>{{end}}`, `<i>a</i><i>b</i><i>c</i>`},
		{"range with index and element", "text", `{{range $i, $v := .items}}{{$i}}{{$v}} {{end}}`, `0a 1b 2c `},
		{"range over a map", "text", `{{range $k, $v := .m}}{{$k}}={{$v}};{{end}}`, `k1=v1;k2=v2;`},
		{"range else on a missing key", "text", `{{range .missing}}x{{else}}none{{end}}`, `none`},
		{"range over a small integer", "text", `{{range 3}}*{{end}}`, `***`},
		{"template call", "text", `{{define "n"}}[{{.}}]{{end}}{{template "n" .name}}`, `[Ann]`},
		{"template call without data", "text", `{{define "n"}}[{{.}}]{{end}}{{template "n"}}`, `[<no value>]`},
		{"printf", "text", `{{printf "%-5s|%05.1f" .name 3.14159}}`, `Ann  |003.1`},
		{"html in text", "text", `{{html "<b>"}}`, `&lt;b&gt;`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := templating.Render(tc.kind, tc.body, payload)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestCheckHTML_RefusesRunawayTemplates(t *testing.T) {
	for _, body := range []string{
		`{{range 5000000}}<p>x</p>{{end}}`,
		`{{range 2000000000}}{{end}}`,
		`{{range 50000}}{{printf "%1000s" "x"}}{{end}}`,
		`{{printf "%999999999d" 1}}`,
	} {
		start := time.Now()
		err := templating.CheckHTML(body)
		requireFast(t, start)
		require.Error(t, err, body)
	}
}

// The layout from the review: a range over a large integer that would render on
// every send. It is refused when it is parsed, before it runs.
func TestValidateLayout_RefusesRangeBombFast(t *testing.T) {
	start := time.Now()
	err := templating.ValidateLayout(templating.Layout{
		HTML: `{{range 5000000}}<p>{{$.Brand.Name}}</p>{{end}}{{.Content}}`,
	})
	requireFast(t, start)
	require.ErrorContains(t, err, "{{range}} is not supported in a layout")
}

// A layout without a loop can still render far more than its source: every
// render is cut off at the cap.
func TestValidateLayout_OutputBombIsCutOff(t *testing.T) {
	bomb := strings.Repeat(`{{printf "%1000s" .Brand.Name}}`, (templating.MaxLayoutHTMLBytes-100)/32)
	cases := []struct {
		name   string
		layout templating.Layout
		field  string
	}{
		{"html", templating.Layout{HTML: bomb + "{{.Content}}"}, "html"},
		{"text header", templating.Layout{HTML: minimalLayout, TextHeader: strings.Repeat(`{{printf "%1000s" "x"}}`, 50)}, "text_header"},
		{"text footer range", templating.Layout{HTML: minimalLayout, TextFooter: `{{range 5000000}}x{{end}}`}, "text_footer"},
		{"text footer template", templating.Layout{HTML: minimalLayout, TextFooter: `{{template "layout_text"}}`}, "text_footer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			start := time.Now()
			err := templating.ValidateLayout(tc.layout)
			requireFast(t, start)
			var le *templating.LayoutError
			require.ErrorAs(t, err, &le)
			require.Equal(t, tc.field, le.Problems[0].Field, err.Error())
		})
	}

	_, err := templating.WrapHTML(templating.Layout{HTML: bomb + "{{.Content}}"}, "<p>x</p>", "S")
	require.ErrorIs(t, err, templating.ErrOutputTooLarge)
}

// html/template copies a template it calls from more than one context; the
// guards survive the copy.
func TestRender_GuardsSurviveContextCopies(t *testing.T) {
	body := `{{define "x"}}{{range .items}}{{.}}{{end}}{{end}}<p>{{template "x" .}}</p><a href="/{{template "x" .}}">l</a>` +
		`<script>var a = "{{template "x" .}}";</script>`
	got, err := templating.Render(templating.HTMLBodyType, body, map[string]any{"items": []any{"a", "b"}})
	require.NoError(t, err)
	require.Equal(t, `<p>ab</p><a href="/ab">l</a><script>var a = "ab";</script>`, got)

	_, err = templating.Render(templating.HTMLBodyType, body, map[string]any{"items": make([]any, templating.MaxTemplateSteps)})
	require.ErrorIs(t, err, templating.ErrTooManySteps)
}
