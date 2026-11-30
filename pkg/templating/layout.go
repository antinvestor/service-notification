package templating

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	htmltemplate "html/template"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/template"
	"text/template/parse"
	"time"
	"unicode"

	"golang.org/x/net/html"
)

// A layout is a partition's HTML document that every HTML email body is placed in.
//
// The layout is an html/template with one content slot, {{.Content}}, where the
// rendered template body goes as trusted HTML. It can also use {{.Brand.*}} (the
// partition's brand variables), {{.Subject}} (the rendered subject) and {{.Year}}.
// Optional plain-text header and footer lines go around the text part of an email;
// they are text/templates with the same variables, without Content.
//
// Layouts are written by partition administrators, but email clients and the
// people reading the mail trust them, so a layout may not contain scripts,
// frames, forms, embedded objects, event handlers or script URLs. Inline styles
// and <style> blocks are allowed.

// ContentSlot is the one action a layout must contain, where the body goes.
const ContentSlot = "{{.Content}}"

// Size limits. Gmail clips messages over about 100 KiB, so a layout has to stay
// well below that to leave room for the body.
const (
	MaxLayoutHTMLBytes  = 64 << 10
	MaxLayoutTextBytes  = 2 << 10
	maxBrandTextBytes   = 200
	maxBrandAddrBytes   = 500
	maxBrandURLBytes    = 2048
	layoutTemplateName  = "layout"
	layoutContentField  = "Content"
	compiledLayoutLimit = 256
)

//go:embed default_layout.html
var defaultLayoutHTML string

// DefaultLayoutHTML is the platform's built-in layout: a centred, responsive,
// email-safe table that shows the brand logo or name, the body and a footer with
// the address and help and unsubscribe links when they are set.
func DefaultLayoutHTML() string { return defaultLayoutHTML }

// Brand holds a partition's brand variables, available to layouts as {{.Brand.*}}.
type Brand struct {
	Name           string `json:"name,omitempty"`
	LogoURL        string `json:"logo_url,omitempty"`
	PrimaryColor   string `json:"primary_color,omitempty"`
	FooterAddress  string `json:"footer_address,omitempty"`
	UnsubscribeURL string `json:"unsubscribe_url,omitempty"`
	HelpURL        string `json:"help_url,omitempty"`
}

// Layout is a layout's content.
type Layout struct {
	HTML       string `json:"html"`
	TextHeader string `json:"text_header,omitempty"`
	TextFooter string `json:"text_footer,omitempty"`
	Brand      Brand  `json:"brand"`
}

// DefaultLayout is the platform layout, without brand variables.
func DefaultLayout() Layout { return Layout{HTML: defaultLayoutHTML} }

// Problem is one reason a layout was refused.
type Problem struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// LayoutError lists every problem found in a layout.
type LayoutError struct {
	Problems []Problem
}

func (e *LayoutError) Error() string {
	parts := make([]string, 0, len(e.Problems))
	for _, p := range e.Problems {
		parts = append(parts, p.Field+": "+p.Message)
	}
	return "invalid layout: " + strings.Join(parts, "; ")
}

func (e *LayoutError) add(field, format string, args ...any) {
	e.Problems = append(e.Problems, Problem{Field: field, Message: fmt.Sprintf(format, args...)})
}

// layoutData is what a layout's html is executed against.
type layoutData struct {
	Content htmltemplate.HTML
	Brand   Brand
	Subject string
	Year    int
}

// textData is what the text header and footer are executed against.
type textData struct {
	Brand   Brand
	Subject string
	Year    int
}

// sampleSubject is the subject layouts are checked with when they are saved.
const sampleSubject = "Sample subject"

var (
	hexColour = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	// errUnsafeLayout marks output that contains markup a layout may not produce.
	errUnsafeLayout = errors.New("unsafe markup")
)

// ValidateLayout checks a layout before it is saved: the html must be an
// html/template with the content slot exactly once, at the top level, that
// renders with the layout's brand variables to markup without scripts, frames,
// forms, objects, event handlers or script URLs; the text header and footer must
// be text/templates that render; the brand variables must be well formed. Every
// problem found is reported.
func ValidateLayout(l Layout) error {
	problems := &LayoutError{}
	validateBrand(problems, l.Brand)
	if len(problems.Problems) == 0 {
		validateLayoutHTML(problems, l)
	}
	validateLayoutText(problems, "text_header", l.TextHeader, l.Brand)
	validateLayoutText(problems, "text_footer", l.TextFooter, l.Brand)
	if len(problems.Problems) > 0 {
		return problems
	}
	return nil
}

func validateBrand(problems *LayoutError, b Brand) {
	checkLen := func(field, v string, limit int) {
		if len(v) > limit {
			problems.add(field, "must be at most %d bytes", limit)
		}
		if strings.ContainsFunc(v, unicode.IsControl) {
			problems.add(field, "must not contain control characters")
		}
	}
	checkLen("brand.name", b.Name, maxBrandTextBytes)
	checkLen("brand.footer_address", b.FooterAddress, maxBrandAddrBytes)
	if b.PrimaryColor != "" && !hexColour.MatchString(b.PrimaryColor) {
		problems.add("brand.primary_color", "must be a hex colour such as #1a73e8")
	}
	checkURL := func(field, v string, schemes ...string) {
		if v == "" {
			return
		}
		checkLen(field, v, maxBrandURLBytes)
		u, err := url.Parse(v)
		if err != nil || !containsFold(schemes, u.Scheme) || (u.Scheme != "mailto" && u.Host == "") {
			problems.add(field, "must be an absolute %s URL", strings.Join(schemes, " or "))
		}
	}
	checkURL("brand.logo_url", b.LogoURL, "https")
	checkURL("brand.unsubscribe_url", b.UnsubscribeURL, "https", "http", "mailto")
	checkURL("brand.help_url", b.HelpURL, "https", "http", "mailto")
}

func containsFold(list []string, v string) bool {
	for _, s := range list {
		if strings.EqualFold(s, v) {
			return true
		}
	}
	return false
}

func validateLayoutHTML(problems *LayoutError, l Layout) {
	if strings.TrimSpace(l.HTML) == "" {
		problems.add("html", "is required")
		return
	}
	if len(l.HTML) > MaxLayoutHTMLBytes {
		problems.add("html", "must be at most %d bytes", MaxLayoutHTMLBytes)
		return
	}
	tmpl, err := parseLayout(l.HTML)
	if err != nil {
		problems.add("html", "%v", err)
		return
	}
	// Render with the layout's own brand variables and once with all of them set, so
	// conditional parts are checked the way they will be sent.
	for _, brand := range []Brand{l.Brand, sampleBrand(l.Brand)} {
		if _, err = executeLayout(tmpl, brand, sampleSubject, "<p>content</p>"); err != nil {
			problems.add("html", "%v", err)
			return
		}
	}
}

// sampleBrand fills every unset brand variable with a placeholder.
func sampleBrand(b Brand) Brand {
	set := func(v *string, sample string) {
		if *v == "" {
			*v = sample
		}
	}
	set(&b.Name, "Brand")
	set(&b.LogoURL, "https://example.com/logo.png")
	set(&b.PrimaryColor, "#1a73e8")
	set(&b.FooterAddress, "1 Example Street")
	set(&b.UnsubscribeURL, "https://example.com/unsubscribe")
	set(&b.HelpURL, "https://example.com/help")
	return b
}

func validateLayoutText(problems *LayoutError, field, body string, brand Brand) {
	if body == "" {
		return
	}
	if len(body) > MaxLayoutTextBytes {
		problems.add(field, "must be at most %d bytes", MaxLayoutTextBytes)
		return
	}
	for _, b := range []Brand{brand, sampleBrand(brand)} {
		if _, err := renderLayoutText(body, b, sampleSubject); err != nil {
			problems.add(field, "%v", err)
			return
		}
	}
}

// parseLayout parses a layout's html and checks its structure: no named
// templates and the content slot exactly once, as a top-level {{.Content}}.
func parseLayout(body string) (*htmltemplate.Template, error) {
	// The functions are bound to a budget per render (executeLayout); these only
	// let the template parse.
	tmpl, err := htmltemplate.New(layoutTemplateName).Funcs(newRenderBudget().funcs()).Parse(body)
	if err != nil {
		return nil, err
	}
	if len(tmpl.Templates()) > 1 {
		return nil, errors.New("{{define}} and {{block}} are not supported in a layout")
	}
	if err = checkLayoutTree(tmpl.Tree); err != nil {
		return nil, err
	}
	if tmpl.Tree == nil || tmpl.Tree.Root == nil {
		return nil, fmt.Errorf("must contain the content slot %s", ContentSlot)
	}
	slots := 0
	for _, node := range tmpl.Tree.Root.Nodes {
		if isContentSlot(node) {
			slots++
		}
	}
	uses := 0
	walkTree(tmpl.Tree.Root, func(node parse.Node) {
		switch n := node.(type) {
		case *parse.FieldNode:
			if slices.Contains(n.Ident, layoutContentField) {
				uses++
			}
		case *parse.VariableNode:
			if len(n.Ident) > 1 && slices.Contains(n.Ident[1:], layoutContentField) {
				uses++
			}
		case *parse.ChainNode:
			if slices.Contains(n.Field, layoutContentField) {
				uses++
			}
		}
	})
	switch {
	case slots == 0 && uses == 0:
		return nil, fmt.Errorf("must contain the content slot %s", ContentSlot)
	case slots != 1 || uses != 1:
		return nil, fmt.Errorf("must contain the content slot %s exactly once, outside {{if}} and {{with}}",
			ContentSlot)
	}
	guardTrees([]*parse.Tree{tmpl.Tree})
	return tmpl, nil
}

// checkLayoutTree refuses {{range}} and {{template}}: a layout has no lists to
// loop over and no other templates to call, and both are ways to make a small
// layout render without end on every send.
func checkLayoutTree(tree *parse.Tree) error {
	if tree == nil || tree.Root == nil {
		return nil
	}
	var err error
	walkTree(tree.Root, func(node parse.Node) {
		if err != nil {
			return
		}
		switch node.(type) {
		case *parse.RangeNode:
			err = errors.New("{{range}} is not supported in a layout: layouts have no lists to loop over")
		case *parse.TemplateNode:
			err = errors.New("{{template}} is not supported in a layout")
		}
	})
	return err
}

// isContentSlot reports whether node is exactly {{.Content}}.
func isContentSlot(node parse.Node) bool {
	action, ok := node.(*parse.ActionNode)
	if !ok || action.Pipe == nil || len(action.Pipe.Decl) > 0 || len(action.Pipe.Cmds) != 1 {
		return false
	}
	args := action.Pipe.Cmds[0].Args
	if len(args) != 1 {
		return false
	}
	field, ok := args[0].(*parse.FieldNode)
	return ok && len(field.Ident) == 1 && field.Ident[0] == layoutContentField
}

// walkTree calls fn for node and every node below it.
func walkTree(node parse.Node, fn func(parse.Node)) {
	if node == nil {
		return
	}
	fn(node)
	switch n := node.(type) {
	case *parse.ListNode:
		if n == nil {
			return
		}
		for _, c := range n.Nodes {
			walkTree(c, fn)
		}
	case *parse.ActionNode:
		walkPipe(n.Pipe, fn)
	case *parse.IfNode:
		walkBranch(&n.BranchNode, fn)
	case *parse.RangeNode:
		walkBranch(&n.BranchNode, fn)
	case *parse.WithNode:
		walkBranch(&n.BranchNode, fn)
	case *parse.TemplateNode:
		walkPipe(n.Pipe, fn)
	case *parse.PipeNode:
		walkPipe(n, fn)
	case *parse.ChainNode:
		walkTree(n.Node, fn)
	}
}

func walkBranch(b *parse.BranchNode, fn func(parse.Node)) {
	walkPipe(b.Pipe, fn)
	if b.List != nil {
		walkTree(b.List, fn)
	}
	if b.ElseList != nil {
		walkTree(b.ElseList, fn)
	}
}

func walkPipe(p *parse.PipeNode, fn func(parse.Node)) {
	if p == nil {
		return
	}
	for _, cmd := range p.Cmds {
		for _, arg := range cmd.Args {
			walkTree(arg, fn)
		}
	}
}

// contentMarker stands in for the body while the layout renders; it is replaced
// by the body afterwards, so the layout's own markup can be checked without the
// body. It is an HTML comment no escaped value can produce, with a random part.
var contentMarker = func() string {
	var nonce [12]byte
	_, _ = rand.Read(nonce[:])
	return "<!--layout-content-" + hex.EncodeToString(nonce[:]) + "-->"
}()

// executeLayout renders a parsed layout around content and checks the layout's
// own output for unsafe markup.
func executeLayout(tmpl *htmltemplate.Template, brand Brand, subject, content string) (string, error) {
	// Each render gets its own copy with functions bound to its own budget; tmpl
	// itself is never executed, so it can be cloned again.
	run, err := tmpl.Clone()
	if err != nil {
		return "", err
	}
	run.Funcs(newRenderBudget().funcs())
	var out bytes.Buffer
	err = run.Execute(newCappedWriter(&out, MaxLayoutRenderedBytes), layoutData{
		//nolint:gosec // G203: a marker replaced by the body below; the body is the trusted render of a template.
		Content: htmltemplate.HTML(contentMarker),
		Brand:   brand,
		Subject: subject,
		Year:    time.Now().UTC().Year(),
	})
	if err != nil {
		return "", err
	}
	rendered := out.String()
	if strings.Count(rendered, contentMarker) != 1 {
		return "", fmt.Errorf("the content slot %s must render exactly once", ContentSlot)
	}
	if strings.Contains(rendered, "ZgotmplZ") {
		return "", errors.New("a variable is used where html/template refuses it (output contains ZgotmplZ)")
	}
	if err = checkLayoutMarkup(rendered); err != nil {
		return "", err
	}
	return strings.Replace(rendered, contentMarker, content, 1), nil
}

// Markup a layout may not produce.
var (
	forbiddenElements = map[string]struct{}{
		"script": {}, "iframe": {}, "frame": {}, "frameset": {}, "form": {}, "input": {},
		"button": {}, "textarea": {}, "select": {}, "object": {}, "embed": {}, "applet": {},
		"base": {}, "link": {}, "portal": {}, "noscript": {},
		// Raw-text elements whose content a browser does not parse as markup, but
		// sanitisers and some email clients do: markup hidden in them is read
		// differently by the check here and by the client.
		"noembed": {}, "noframes": {}, "xmp": {}, "plaintext": {},
		// Foreign content parses differently (and can animate attributes into script
		// URLs); email clients do not render it reliably anyway.
		"svg": {}, "math": {},
	}
	urlAttributes = map[string]struct{}{
		"href": {}, "src": {}, "background": {}, "action": {}, "formaction": {}, "poster": {},
		"cite": {}, "longdesc": {}, "xlink:href": {}, "data": {}, "srcset": {},
	}
	forbiddenAttributes = map[string]struct{}{"srcdoc": {}, "formaction": {}, "action": {}}
	// The CSS property for old IE HTML components is spelt the US way.
	forbiddenCSS  = []string{"expression(", "javascript:", "vbscript:", "-moz-binding", "behavior:", "@import"} //nolint:misspell // CSS property name
	safeDataImage = regexp.MustCompile(`^data:image/(png|gif|jpeg|webp);base64,`)
)

// checkLayoutMarkup refuses scripts, frames, forms, embedded objects, SVG and
// MathML, event handlers, script and data URLs (data images in src excepted) and
// active CSS. The output is parsed the way a browser parses it (a tokenizer alone
// would read <svg><style><img onerror=...> as CSS text), and every element and
// <style> text is checked.
func checkLayoutMarkup(rendered string) error {
	doc, err := html.Parse(strings.NewReader(rendered))
	if err != nil {
		return err
	}
	return walkDOM(doc)
}

func walkDOM(n *html.Node) error {
	switch n.Type {
	case html.ElementNode:
		if err := checkElement(html.Token{Data: n.Data, Attr: n.Attr}); err != nil {
			return err
		}
	case html.TextNode:
		if n.Parent != nil && n.Parent.Type == html.ElementNode && strings.EqualFold(n.Parent.Data, "style") {
			if err := checkCSS(n.Data); err != nil {
				return fmt.Errorf("<style>: %w", err)
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if err := walkDOM(c); err != nil {
			return err
		}
	}
	return nil
}

func checkElement(tok html.Token) error {
	name := strings.ToLower(tok.Data)
	if _, bad := forbiddenElements[name]; bad {
		return fmt.Errorf("%w: <%s> elements are not allowed", errUnsafeLayout, name)
	}
	for _, attr := range tok.Attr {
		key := strings.ToLower(attr.Key)
		if attr.Namespace != "" {
			key = strings.ToLower(attr.Namespace) + ":" + key
		}
		if strings.HasPrefix(key, "on") {
			return fmt.Errorf("%w: event handler %s on <%s> is not allowed", errUnsafeLayout, attr.Key, name)
		}
		if _, bad := forbiddenAttributes[key]; bad {
			return fmt.Errorf("%w: attribute %s on <%s> is not allowed", errUnsafeLayout, attr.Key, name)
		}
		if name == "meta" && key == "http-equiv" && strings.EqualFold(strings.TrimSpace(attr.Val), "refresh") {
			return fmt.Errorf("%w: <meta http-equiv=refresh> is not allowed", errUnsafeLayout)
		}
		if key == "style" {
			if err := checkCSS(attr.Val); err != nil {
				return fmt.Errorf("style on <%s>: %w", name, err)
			}
		}
		if _, isURL := urlAttributes[key]; isURL {
			if err := checkURLValue(name, key, attr.Val); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkURLValue(element, attr, value string) error {
	compact := strings.ToLower(strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return -1
		}
		return r
	}, value))
	for _, scheme := range []string{"javascript:", "vbscript:", "data:"} {
		if !strings.Contains(compact, scheme) {
			continue
		}
		if scheme == "data:" && attr == "src" && element == "img" && safeDataImage.MatchString(compact) {
			continue
		}
		return fmt.Errorf("%w: %s URL in %s on <%s> is not allowed", errUnsafeLayout,
			strings.TrimSuffix(scheme, ":"), attr, element)
	}
	return nil
}

func checkCSS(css string) error {
	lower := strings.ToLower(normaliseCSS(css))
	for _, bad := range forbiddenCSS {
		if strings.Contains(lower, bad) {
			return fmt.Errorf("%w: %q is not allowed in CSS", errUnsafeLayout, bad)
		}
	}
	return nil
}

// normaliseCSS undoes what lets a CSS keyword hide from a substring match:
// escapes are decoded (a hex escape such as \69 or \000069 with one optional
// trailing whitespace, and \ before any other character is that character; an
// escaped newline is dropped), comments are removed without a trace (old
// Internet Explorer joined exp/**/ression) and so is whitespace (a colon or
// parenthesis after a space is still active). The result is only matched against, never
// sent.
func normaliseCSS(css string) string {
	var b strings.Builder
	b.Grow(len(css))
	for i := 0; i < len(css); i++ {
		c := css[i]
		switch {
		case c == '/' && i+1 < len(css) && css[i+1] == '*':
			end := strings.Index(css[i+2:], "*/")
			if end < 0 {
				return stripSpace(b.String())
			}
			i += 2 + end + 1
		case c == '\\' && i+1 < len(css):
			i++
			j := i
			for j < len(css) && j-i < 6 && isHexDigit(css[j]) {
				j++
			}
			if j == i {
				// \ before a newline is a line continuation; before anything else it is
				// that character.
				if css[i] != '\n' && css[i] != '\r' && css[i] != '\f' {
					b.WriteByte(css[i])
				}
				continue
			}
			code, _ := strconv.ParseUint(css[i:j], 16, 32)
			r := rune(code)
			if r == 0 || r > unicode.MaxRune || (r >= 0xD800 && r <= 0xDFFF) {
				r = unicode.ReplacementChar
			}
			b.WriteRune(r)
			// The whitespace that may end a hex escape is removed with the rest below.
			i = j - 1
		default:
			b.WriteByte(c)
		}
	}
	return stripSpace(b.String())
}

func stripSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func renderLayoutText(body string, brand Brand, subject string) (string, error) {
	tmpl, err := template.New("layout_text").Funcs(newRenderBudget().funcs()).Parse(body)
	if err != nil {
		return "", err
	}
	if len(tmpl.Templates()) > 1 {
		return "", errors.New("{{define}} and {{block}} are not supported")
	}
	if err = checkLayoutTree(tmpl.Tree); err != nil {
		return "", err
	}
	guardTrees([]*parse.Tree{tmpl.Tree})
	var out bytes.Buffer
	if err = tmpl.Execute(newCappedWriter(&out, MaxLayoutTextRenderedBytes), textData{Brand: brand, Subject: subject, Year: time.Now().UTC().Year()}); err != nil {
		return "", err
	}
	return out.String(), nil
}

// compiledLayouts caches parsed, checked and guarded layouts by their html. They
// are never executed: executeLayout runs a clone.
var compiledLayouts = struct {
	sync.Mutex
	m map[string]*htmltemplate.Template
}{m: map[string]*htmltemplate.Template{}}

func compiledLayout(body string) (*htmltemplate.Template, error) {
	compiledLayouts.Lock()
	tmpl, ok := compiledLayouts.m[body]
	compiledLayouts.Unlock()
	if ok {
		return tmpl, nil
	}
	tmpl, err := parseLayout(body)
	if err != nil {
		return nil, err
	}
	compiledLayouts.Lock()
	if len(compiledLayouts.m) >= compiledLayoutLimit {
		compiledLayouts.m = map[string]*htmltemplate.Template{}
	}
	compiledLayouts.m[body] = tmpl
	compiledLayouts.Unlock()
	return tmpl, nil
}

// WrapHTML places a rendered html body in the layout's content slot. The body is
// inserted as is: it is the output of an html template, already escaped.
func WrapHTML(l Layout, content, subject string) (string, error) {
	tmpl, err := compiledLayout(l.HTML)
	if err != nil {
		return "", fmt.Errorf("layout: %w", err)
	}
	out, err := executeLayout(tmpl, l.Brand, subject, content)
	if err != nil {
		return "", fmt.Errorf("layout: %w", err)
	}
	return out, nil
}

// WrapText puts the layout's text header and footer, when it has them, around a
// rendered text body, separated by blank lines.
func WrapText(l Layout, body, subject string) (string, error) {
	if l.TextHeader == "" && l.TextFooter == "" {
		return body, nil
	}
	parts := make([]string, 0, 3)
	for _, part := range []struct{ name, body string }{{"header", l.TextHeader}, {"", body}, {"footer", l.TextFooter}} {
		text := part.body
		if part.name != "" && text != "" {
			rendered, err := renderLayoutText(text, l.Brand, subject)
			if err != nil {
				return "", fmt.Errorf("layout text %s: %w", part.name, err)
			}
			text = rendered
		}
		if text = strings.TrimSpace(text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n"), nil
}

// IsFullDocument reports whether a rendered html body is a complete document
// (it has an <html> or <body> element or starts with a doctype) rather than
// content for a layout.
func IsFullDocument(body string) bool {
	z := html.NewTokenizer(strings.NewReader(body))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return false
		case html.DoctypeToken:
			return true
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			if n := string(name); n == "html" || n == "body" {
				return true
			}
		}
	}
}
