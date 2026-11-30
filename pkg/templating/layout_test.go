package templating_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antinvestor/service-notification/pkg/templating"
)

const minimalLayout = `<!DOCTYPE html><html><body style="margin:0"><div style="color:{{.Brand.PrimaryColor}}">{{.Brand.Name}}</div>{{.Content}}</body></html>`

func TestDefaultLayout_IsValid(t *testing.T) {
	require.NoError(t, templating.ValidateLayout(templating.DefaultLayout()))
	require.NoError(t, templating.ValidateLayout(templating.Layout{
		HTML: templating.DefaultLayoutHTML(),
		Brand: templating.Brand{
			Name: "Stawi CV", LogoURL: "https://cdn.stawi.org/logo.png", PrimaryColor: "#0b8457",
			FooterAddress: "Nairobi, Kenya", UnsubscribeURL: "https://stawi.org/u", HelpURL: "mailto:help@stawi.org",
		},
	}))
}

func TestValidateLayout_Refusals(t *testing.T) {
	cases := []struct {
		name   string
		layout templating.Layout
		want   string
	}{
		{"empty", templating.Layout{}, "html: is required"},
		{"no slot", templating.Layout{HTML: `<html><body>hi</body></html>`}, "must contain the content slot"},
		{"two slots", templating.Layout{HTML: `{{.Content}}<hr>{{.Content}}`}, "exactly once"},
		{"slot in if", templating.Layout{HTML: `{{if .Brand.Name}}{{.Content}}{{end}}`}, "exactly once"},
		{"slot in with", templating.Layout{HTML: `{{with .Brand}}{{$.Content}}{{end}}`}, "exactly once"},
		{"range", templating.Layout{HTML: `{{range .Brand.Name}}{{end}}{{.Content}}`}, "{{range}} is not supported"},
		{"slot piped", templating.Layout{HTML: `{{.Content | print}}`}, "exactly once"},
		{"parse error", templating.Layout{HTML: `{{.Content}}{{if}}`}, "html:"},
		{"define", templating.Layout{HTML: `{{define "x"}}y{{end}}{{.Content}}`}, "not supported"},
		{"template call", templating.Layout{HTML: `{{.Content}}{{template "layout" .}}`}, "not supported"},
		{"unknown variable", templating.Layout{HTML: `{{.Content}}{{.Brand.Colour}}`}, "Colour"},
		{"script", templating.Layout{HTML: `{{.Content}}<script>alert(1)</script>`}, "<script> elements are not allowed"},
		{"iframe", templating.Layout{HTML: `{{.Content}}<iframe src="https://x"></iframe>`}, "<iframe>"},
		{"form", templating.Layout{HTML: `{{.Content}}<form><input name=a></form>`}, "<form>"},
		{"object", templating.Layout{HTML: `{{.Content}}<object data="x.swf"></object>`}, "<object>"},
		{"svg style smuggling", templating.Layout{HTML: `{{.Content}}<svg><style><img src=x onerror=alert(1)></style></svg>`}, "not allowed"},
		{"svg title smuggling", templating.Layout{HTML: `{{.Content}}<svg><title><img src=x onerror=alert(1)></title></svg>`}, "not allowed"},
		{"math smuggling", templating.Layout{HTML: `{{.Content}}<math><mtext><style><img src=x onerror=alert(1)></style></mtext></math>`}, "not allowed"},
		{"svg animate", templating.Layout{HTML: `{{.Content}}<svg><a><animate attributeName="href" to="javascript:alert(1)"/></a></svg>`}, "<svg>"},
		{"event handler", templating.Layout{HTML: `<body onload="x()">{{.Content}}</body>`}, "event handler"},
		{"javascript link", templating.Layout{HTML: `{{.Content}}<a href=" java&#x09;script:alert(1)">x</a>`}, "javascript URL"},
		{"data link", templating.Layout{HTML: `{{.Content}}<a href="data:text/html,x">x</a>`}, "data URL"},
		{"css expression", templating.Layout{HTML: `{{.Content}}<p style="width:expression(alert(1))">x</p>`}, "expression("},
		{"css import", templating.Layout{HTML: `<style>@import url(https://x/y.css);</style>{{.Content}}`}, "@import"},
		{"meta refresh", templating.Layout{HTML: `<meta http-equiv="refresh" content="0;url=https://x">{{.Content}}`}, "refresh"},
		{"bad colour", templating.Layout{HTML: minimalLayout, Brand: templating.Brand{PrimaryColor: "red;background:url(x)"}}, "brand.primary_color"},
		{"bad logo url", templating.Layout{HTML: minimalLayout, Brand: templating.Brand{LogoURL: "javascript:alert(1)"}}, "brand.logo_url"},
		{"http logo url", templating.Layout{HTML: minimalLayout, Brand: templating.Brand{LogoURL: "http://x/logo.png"}}, "brand.logo_url"},
		{"relative help url", templating.Layout{HTML: minimalLayout, Brand: templating.Brand{HelpURL: "/help"}}, "brand.help_url"},
		{"long name", templating.Layout{HTML: minimalLayout, Brand: templating.Brand{Name: strings.Repeat("x", 201)}}, "brand.name"},
		{"too big", templating.Layout{HTML: "{{.Content}}" + strings.Repeat("x", templating.MaxLayoutHTMLBytes)}, "at most"},
		{"bad text header", templating.Layout{HTML: minimalLayout, TextHeader: "{{.Nope}}"}, "text_header"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := templating.ValidateLayout(tc.layout)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
			var le *templating.LayoutError
			require.ErrorAs(t, err, &le)
			require.NotEmpty(t, le.Problems)
		})
	}
}

// html/template escapes a "<" that does not start a tag in the template text, so a
// tag cannot be assembled from template actions.
func TestWrapHTML_TagsCannotBeBuiltFromActions(t *testing.T) {
	out, err := templating.WrapHTML(templating.Layout{HTML: `{{.Content}}<{{if true}}script{{end}}>alert(1)`}, "x", "S")
	require.NoError(t, err)
	require.NotContains(t, out, "<script")
}

func TestValidateLayout_AllowsInlineStylesAndDataImages(t *testing.T) {
	l := templating.Layout{HTML: `<style>.a{color:#000}</style><table style="width:100%"><tr><td>` +
		`<img src="data:image/png;base64,iVBORw0KGgo=" alt="">{{.Content}}</td></tr></table>`,
		TextHeader: "{{.Brand.Name}}", TextFooter: "Sent by {{.Brand.Name}} {{.Year}}"}
	require.NoError(t, templating.ValidateLayout(l))
}

func TestWrapHTML_InsertsBodyAsTrustedHTMLAndEscapesBrand(t *testing.T) {
	l := templating.Layout{HTML: minimalLayout, Brand: templating.Brand{Name: `<b>Acme & Co</b>`, PrimaryColor: "#123456"}}
	out, err := templating.WrapHTML(l, `<p>Hello <a href="https://x">there</a></p>`, "Hi")
	require.NoError(t, err)
	require.Equal(t, `<!DOCTYPE html><html><body style="margin:0"><div style="color:#123456">&lt;b&gt;Acme &amp; Co&lt;/b&gt;</div>`+
		`<p>Hello <a href="https://x">there</a></p></body></html>`, out)

	// A body containing the content marker text cannot inject into the layout twice.
	out, err = templating.WrapHTML(l, "{{.Content}}", "Hi")
	require.NoError(t, err)
	require.Contains(t, out, "{{.Content}}")
}

func TestWrapHTML_DefaultLayoutShowsBrand(t *testing.T) {
	l := templating.DefaultLayout()
	plain, err := templating.WrapHTML(l, "<p>body</p>", "Subject <x>")
	require.NoError(t, err)
	require.Contains(t, plain, "<p>body</p>")
	require.Contains(t, plain, "<title>Subject &lt;x&gt;</title>")
	require.NotContains(t, plain, "<img")
	require.NotContains(t, plain, "Unsubscribe")

	l.Brand = templating.Brand{Name: "Stawi", LogoURL: "https://cdn/logo.png", UnsubscribeURL: "https://stawi/u", PrimaryColor: "#0b8457"}
	branded, err := templating.WrapHTML(l, "<p>body</p>", "S")
	require.NoError(t, err)
	require.Contains(t, branded, `<img src="https://cdn/logo.png" alt="Stawi"`)
	require.Contains(t, branded, `href="https://stawi/u"`)
	require.Contains(t, branded, "#0b8457")
}

func TestWrapText(t *testing.T) {
	l := templating.Layout{TextHeader: "{{.Brand.Name}}", TextFooter: "Help: {{.Brand.HelpURL}}",
		Brand: templating.Brand{Name: "Stawi", HelpURL: "https://stawi/help"}}
	out, err := templating.WrapText(l, "Your code is 1234", "S")
	require.NoError(t, err)
	require.Equal(t, "Stawi\n\nYour code is 1234\n\nHelp: https://stawi/help", out)

	out, err = templating.WrapText(templating.Layout{}, "unchanged ", "S")
	require.NoError(t, err)
	require.Equal(t, "unchanged ", out)
}

func TestIsFullDocument(t *testing.T) {
	for body, want := range map[string]bool{
		`<!DOCTYPE html><html><body>x</body></html>`:        true,
		"  \n<html lang=\"en\"><head></head></html>":        true,
		`<!-- c --><HTML><BODY>x</BODY></HTML>`:             true,
		`<body style="x">only body</body>`:                  true,
		`<p>Hello</p><table><tr><td>x</td></tr></table>`:    false,
		`Plain text mentioning <html> escaped &lt;html&gt;`: true,
		`Plain text mentioning &lt;html&gt;`:                false,
		``:                                                  false,
	} {
		require.Equal(t, want, templating.IsFullDocument(body), body)
	}
}

// CSS escapes and comments cannot hide a refused keyword from the check.
func TestValidateLayout_RefusesObfuscatedCSS(t *testing.T) {
	cases := []struct {
		name string
		html string
	}{
		{"hex escaped import", `<style>@\69mport url(https://evil/x.css);</style>{{.Content}}`},
		{"hex escape with trailing space", `<style>@\69 mport url(https://evil/x.css);</style>{{.Content}}`},
		{"six digit hex escape", `<style>@\000069mport url(https://evil/x.css);</style>{{.Content}}`},
		{"uppercase hex escape", `<style>@\49MPORT url(https://evil/x.css);</style>{{.Content}}`},
		{"escaped letter import", `<style>@\import url(https://evil/x.css);</style>{{.Content}}`},
		{"commented import", `<style>@im/**/port url(https://evil/x.css);</style>{{.Content}}`},
		{"escaped expression", `<p style="width:expr\65ssion(alert(1))">x</p>{{.Content}}`},
		{"commented expression", `<p style="width:exp/* x */ression(alert(1))">x</p>{{.Content}}`},
		{"spaced expression", `<p style="width:expression (alert(1))">x</p>{{.Content}}`},
		{"escaped javascript url", `<style>.a{background:url(javascr\69pt:alert(1))}</style>{{.Content}}`},
		{"escaped javascript url in style attribute", `<p style="background:url(java\73 cript:alert(1))">x</p>{{.Content}}`},
		{"line continuation", "<style>@imp\\\nort url(https://evil/x.css);</style>{{.Content}}"},
		{"spaced behaviour", `<p style="behavior : url(x.htc)">x</p>{{.Content}}`}, //nolint:misspell // CSS property name
		{"unterminated comment hides nothing", `<style>@\69mport url(x.css); /* open</style>{{.Content}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := templating.ValidateLayout(templating.Layout{HTML: tc.html})
			require.ErrorContains(t, err, "is not allowed in CSS")
		})
	}
}

// CSS that only looks like a refused keyword once escaped is still allowed.
func TestValidateLayout_AllowsOrdinaryEscapedCSS(t *testing.T) {
	l := templating.Layout{HTML: `<style>.a::before{content:"\2014 \00A0"} /* note */ .b{font-family:"Open Sans"}</style>{{.Content}}`}
	require.NoError(t, templating.ValidateLayout(l))
}

// Raw-text elements are parsed differently by browsers, sanitisers and email clients.
func TestValidateLayout_RefusesRawTextElements(t *testing.T) {
	for _, element := range []string{"noembed", "noframes", "xmp", "plaintext"} {
		t.Run(element, func(t *testing.T) {
			err := templating.ValidateLayout(templating.Layout{
				HTML: `<` + element + `><img src=x onerror=alert(1)></` + element + `>{{.Content}}`,
			})
			require.ErrorContains(t, err, "<"+element+"> elements are not allowed")
		})
	}
}
