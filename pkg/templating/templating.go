// Package templating renders notification template bodies.
//
// The "html" body type is rendered with html/template. Every payload value is
// escaped for the context it lands in (element text, attribute, URL, JS, CSS);
// the template author's own markup is kept as is, and unsafe URL values
// (javascript:) in URL attributes become "#ZgotmplZ". Payload values are plain
// text, so a value that is already escaped is escaped again.
//
// The one exception is a top-level payload key ending in "_html" (for example
// "report_html"). Its value is HTML the caller wants rendered: it is passed
// through a strict allowlist sanitiser (which keeps a few inline styles with
// constrained values) and then inserted as trusted markup.
// Nested keys are not treated this way.
//
// Every other body type and the subject are not HTML: they use text/template
// and nothing in them is escaped or sanitised.
package templating

import (
	"bytes"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io"
	"regexp"
	"strings"
	"text/template"

	"github.com/microcosm-cc/bluemonday"
)

const (
	// HTMLBodyType is the body type rendered with html/template.
	HTMLBodyType = "html"
	// TrustedHTMLSuffix marks a payload key whose value is sanitised and
	// rendered as HTML in an html body instead of being escaped.
	TrustedHTMLSuffix = "_html"
)

// trustedHTMLPolicy allows basic formatting, headings, lists, tables, links to
// http, https and mailto only, and a small set of inline style properties whose
// values must match the patterns below. It allows no images, no class
// attributes, no event handlers, and drops script, style elements and the
// document head together with their contents. Keep it identical to the
// opportunities notify.SanitizeHTML policy.
var trustedHTMLPolicy = newTrustedHTMLPolicy()

var (
	styleColor      = regexp.MustCompile(`^(#[0-9a-fA-F]{3}|#[0-9a-fA-F]{6}|rgb\(\s*\d{1,3}\s*,\s*\d{1,3}\s*,\s*\d{1,3}\s*\))$`)
	styleFontWeight = regexp.MustCompile(`^(normal|bold|[1-9]00)$`)
	styleFontSize   = regexp.MustCompile(`^\d{1,3}(\.\d{1,2})?(px|em)$`)
	styleTextAlign  = regexp.MustCompile(`^(left|right|center)$`)
	styleBox        = regexp.MustCompile(`^(0|\d{1,3}px)( (0|\d{1,3}px)){0,3}$`)
	styleBorder     = regexp.MustCompile(`^\d{1,2}px solid #([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	styleWidth      = regexp.MustCompile(`^\d{1,4}(px|%)$`)
	styleLineHeight = regexp.MustCompile(`^\d(\.\d{1,2})?$|^\d{1,3}px$`)
)

func newTrustedHTMLPolicy() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements(
		"p", "br", "hr", "div", "span", "blockquote", "pre", "code",
		"b", "strong", "i", "em", "u", "s", "small", "sub", "sup", "mark",
		"h1", "h2", "h3", "h4", "h5", "h6",
		"ul", "ol", "li", "dl", "dt", "dd",
		"table", "caption", "thead", "tbody", "tfoot", "tr", "th", "td",
	)
	p.AllowAttrs("colspan", "rowspan").Matching(bluemonday.Integer).OnElements("th", "td")
	p.AllowAttrs("href").OnElements("a")
	p.AllowStyles("color", "background-color").Matching(styleColor).Globally()
	p.AllowStyles("font-weight").Matching(styleFontWeight).Globally()
	p.AllowStyles("font-size").Matching(styleFontSize).Globally()
	p.AllowStyles("text-align").Matching(styleTextAlign).Globally()
	p.AllowStyles("margin", "padding").Matching(styleBox).Globally()
	p.AllowStyles("border").Matching(styleBorder).Globally()
	p.AllowStyles("width").Matching(styleWidth).Globally()
	p.AllowStyles("line-height").Matching(styleLineHeight).Globally()
	p.AllowURLSchemes("http", "https", "mailto")
	p.RequireParseableURLs(true)
	p.AllowRelativeURLs(false)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	p.RequireNoReferrerOnFullyQualifiedLinks(true)
	p.SkipElementsContent("head", "title", "style", "script", "noscript", "template",
		"iframe", "object", "embed", "svg", "math")
	return p
}

// SanitiseHTML returns caller-supplied HTML reduced to the trusted-HTML allowlist.
func SanitiseHTML(raw string) string {
	return trustedHTMLPolicy.Sanitize(raw) //nolint:misspell // bluemonday API name
}

// Render executes a template body of the given type against payload.
func Render(bodyType, body string, payload map[string]any) (string, error) {
	var out bytes.Buffer
	var err error
	if bodyType == HTMLBodyType {
		err = renderHTML(&out, body, payload)
	} else {
		err = renderText(&out, bodyType, body, payload)
	}
	if err != nil {
		return "", fmt.Errorf("template %s: %w", bodyType, err)
	}
	return out.String(), nil
}

// CheckHTML reports whether an html body can be rendered: it must parse and
// html/template must be able to escape it. It runs the template once against
// an empty payload; missing variables and other execution errors are not
// reported, only parse and escaping errors.
func CheckHTML(body string) error {
	tmpl, err := htmltemplate.New(HTMLBodyType).Parse(body)
	if err != nil {
		return err
	}
	var escErr *htmltemplate.Error
	if err = tmpl.Execute(io.Discard, map[string]any{}); errors.As(err, &escErr) {
		return err
	}
	return nil
}

func renderText(out io.Writer, name, body string, payload map[string]any) error {
	tmpl, err := template.New(name).Parse(body)
	if err != nil {
		return err
	}
	return tmpl.Execute(out, payload)
}

func renderHTML(out io.Writer, body string, payload map[string]any) error {
	tmpl, err := htmltemplate.New(HTMLBodyType).Parse(body)
	if err != nil {
		return err
	}
	return tmpl.Execute(out, withTrustedHTML(payload))
}

// withTrustedHTML returns a copy of payload in which every "_html" key holds
// sanitised markup typed as htmltemplate.HTML. The caller's map is not changed.
func withTrustedHTML(payload map[string]any) map[string]any {
	out := make(map[string]any, len(payload))
	for k, v := range payload {
		if !strings.HasSuffix(k, TrustedHTMLSuffix) || v == nil {
			out[k] = v
			continue
		}
		raw, ok := v.(string)
		if !ok {
			raw = fmt.Sprint(v)
		}
		//nolint:gosec // G203: the value has just been reduced to the allowlist by SanitiseHTML.
		out[k] = htmltemplate.HTML(SanitiseHTML(raw))
	}
	return out
}
