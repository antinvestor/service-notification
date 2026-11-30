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
// through a strict allowlist sanitiser (see trustedHTMLPolicy; kept identical
// to the opportunities notify.SanitizeHTML policy) and then inserted as
// trusted markup.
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

	"github.com/microcosm-cc/bluemonday"
)

const (
	// HTMLBodyType is the body type rendered with html/template.
	HTMLBodyType = "html"
	// TrustedHTMLSuffix marks a payload key whose value is sanitised and
	// rendered as HTML in an html body instead of being escaped.
	TrustedHTMLSuffix = "_html"
)

// trustedHTMLPolicy is the strict allowlist applied to "_html" payload values.
//
// It is kept identical to the opportunities copy, notify.SanitizeHTML in
// github.com/stawi-opportunities/opportunities, pkg/notify/trusted_html.go:
// change both together. The shared allowlist is:
//
//   - elements: p br hr div span h1-h6 strong b em i u small sub sup code pre
//     blockquote ul ol li dl dt dd table thead tbody tfoot tr th td caption,
//     and a (through its href attribute);
//   - attributes: href on a; colspan and rowspan (integers) on td and th;
//   - link schemes: http, https and mailto, and the URL must parse;
//   - inline styles, each only with a value matching its pattern below:
//     color and background-color (#rgb, #rrggbb, rgb(n,n,n)); font-weight
//     (normal, bold, 100-900); font-size (px or em); text-align (left, right,
//     center); margin and padding (0 or px, 1-4 values); border
//     (Npx solid #hex); width (px or %); line-height (unitless or px).
//
// Everything else is removed: script and style elements with their content,
// iframes, forms, images, event handlers, class attributes and every other
// style property or value (url(), expression(), position, named colours).
//
// Opportunities sanitises a value before sending it and this service sanitises
// it again, so it passes both. Link and content handling still differs:
//   - relative URLs are dropped here;
//   - absolute links get rel="noreferrer noopener" here and rel="nofollow" there;
//   - the contents of head, title, noscript, template, iframe, object, embed,
//     svg and math are dropped here as well.
var trustedHTMLPolicy = newTrustedHTMLPolicy()

// Inline style value patterns; identical to the opportunities copy.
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
		"p", "br", "hr", "div", "span", "h1", "h2", "h3", "h4", "h5", "h6",
		"strong", "b", "em", "i", "u", "small", "sub", "sup", "code", "pre", "blockquote",
		"ul", "ol", "li", "dl", "dt", "dd",
		"table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption",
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

// Render executes a template body of the given type against payload. The output
// is capped (MaxRenderedSubjectBytes for SubjectKind, MaxRenderedBodyBytes for
// every other kind) and the render is bounded as described in limits.go.
func Render(bodyType, body string, payload map[string]any) (string, error) {
	var out bytes.Buffer
	w := newCappedWriter(&out, outputCap(bodyType))
	var err error
	if bodyType == HTMLBodyType {
		err = renderHTML(w, body, payload)
	} else {
		err = renderText(w, bodyType, body, payload)
	}
	if err != nil {
		return "", fmt.Errorf("template %s: %w", bodyType, err)
	}
	return out.String(), nil
}

// CheckHTML reports whether an html body can be rendered: it must parse and
// html/template must be able to escape it. It runs the template once against
// an empty payload; missing variables and other execution errors are not
// reported, only parse and escaping errors and renders that exceed the limits
// in limits.go.
func CheckHTML(body string) error {
	tmpl, err := parseHTMLBounded(HTMLBodyType, body, newStepBudget())
	if err != nil {
		return err
	}
	var escErr *htmltemplate.Error
	err = tmpl.Execute(newCappedWriter(io.Discard, MaxRenderedBodyBytes), map[string]any{})
	if errors.As(err, &escErr) || isLimitError(err) {
		return err
	}
	return nil
}

// isLimitError reports whether err is a render stopped by a limit in limits.go.
func isLimitError(err error) bool {
	return errors.Is(err, ErrOutputTooLarge) || errors.Is(err, ErrTooManySteps) ||
		errors.Is(err, ErrFunctionInputTooLarge) || errors.Is(err, ErrFormatTooWide)
}

func renderText(out io.Writer, name, body string, payload map[string]any) error {
	tmpl, err := parseTextBounded(name, body, newStepBudget())
	if err != nil {
		return err
	}
	return tmpl.Execute(out, payload)
}

func renderHTML(out io.Writer, body string, payload map[string]any) error {
	tmpl, err := parseHTMLBounded(HTMLBodyType, body, newStepBudget())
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
