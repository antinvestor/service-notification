package templating

import (
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io"
	"reflect"
	"text/template"
	"text/template/parse"
)

// Render limits. A template's source size does not bound what it renders: a
// loop ({{range N}}, nested ranges over payload lists), templates that call each
// other, or functions such as printf with a large width can produce gigabytes
// from a few bytes. Every render here is bounded three ways:
//
//   - output goes through a writer that stops execution once the cap for that
//     kind of output is reached;
//   - every range element and every {{template}} call costs one step from a
//     per-render budget, so a loop that writes nothing still stops;
//   - printf, print, println, html, js and urlquery refuse oversized input and
//     printf refuses large widths and precisions, so a single call cannot
//     allocate far more than it is given.
const (
	// MaxRenderedBodyBytes bounds a rendered template body of any type.
	MaxRenderedBodyBytes = 1 << 20
	// MaxRenderedSubjectBytes bounds a rendered subject.
	MaxRenderedSubjectBytes = 4 << 10
	// MaxLayoutRenderedBytes bounds a layout's own rendered html, without the body.
	MaxLayoutRenderedBytes = 256 << 10
	// MaxLayoutTextRenderedBytes bounds a rendered text header or footer.
	MaxLayoutTextRenderedBytes = 4 << 10
	// MaxTemplateSteps bounds the range elements and template calls of one render.
	MaxTemplateSteps = 100_000
	// SubjectKind is the template kind of a subject; it renders as text.
	SubjectKind = "subject"

	// maxFuncInputBytes bounds the string input of one call to a formatting or
	// escaping function; its output is at most a small multiple of its input.
	maxFuncInputBytes = 256 << 10
	// maxFormatWidth bounds a printf width or precision.
	maxFormatWidth = 1000

	rangeGuardFunc    = "_render_range_guard"
	templateGuardFunc = "_render_template_guard"
)

var (
	// ErrOutputTooLarge is returned when a render exceeds its output cap.
	ErrOutputTooLarge = errors.New("rendered output is too large")
	// ErrTooManySteps is returned when a render exceeds MaxTemplateSteps.
	ErrTooManySteps = errors.New("template runs too many loop iterations or template calls")
	// ErrFunctionInputTooLarge is returned when a function is given oversized input.
	ErrFunctionInputTooLarge = errors.New("function input is too large")
	// ErrFormatTooWide is returned for a printf width or precision above the limit.
	ErrFormatTooWide = errors.New("printf width or precision is too large")
)

// outputCap returns the output cap for a template kind.
func outputCap(kind string) int {
	if kind == SubjectKind {
		return MaxRenderedSubjectBytes
	}
	return MaxRenderedBodyBytes
}

// cappedWriter passes writes on until limit bytes have been written, then fails
// every write. text/template stops executing on the first failed write.
type cappedWriter struct {
	w       io.Writer
	written int
	limit   int
}

func newCappedWriter(w io.Writer, limit int) *cappedWriter {
	return &cappedWriter{w: w, limit: limit}
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if c.written+len(p) > c.limit {
		return 0, fmt.Errorf("%w: the limit is %d bytes", ErrOutputTooLarge, c.limit)
	}
	c.written += len(p)
	return c.w.Write(p)
}

// stepBudget counts the range elements and template calls of one render.
type stepBudget struct {
	left int
}

func (b *stepBudget) spend(n int) error {
	b.left -= n
	if b.left < 0 {
		return fmt.Errorf("%w: the limit is %d", ErrTooManySteps, MaxTemplateSteps)
	}
	return nil
}

// rangeGuard is appended to every range pipeline. It charges the number of
// elements the range will visit and passes the value through unchanged.
func (b *stepBudget) rangeGuard(v reflect.Value) (reflect.Value, error) {
	inner := v
	for inner.IsValid() && (inner.Kind() == reflect.Pointer || inner.Kind() == reflect.Interface) {
		if inner.IsNil() {
			return v, nil
		}
		inner = inner.Elem()
	}
	if !inner.IsValid() {
		return v, nil
	}
	n := 0
	switch inner.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map, reflect.String:
		n = inner.Len()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n = int(min(max(inner.Int(), 0), int64(MaxTemplateSteps)+1))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		n = int(min(inner.Uint(), uint64(MaxTemplateSteps)+1))
	case reflect.Func, reflect.Chan:
		return reflect.Value{}, errors.New("ranging over functions and channels is not supported")
	default:
		// Anything else is refused by range itself.
	}
	if err := b.spend(n); err != nil {
		return reflect.Value{}, err
	}
	return v, nil
}

// templateGuard is appended to every {{template}} call's pipeline. It charges
// one step and passes the call's data through unchanged.
func (b *stepBudget) templateGuard(args ...reflect.Value) (reflect.Value, error) {
	if err := b.spend(1); err != nil {
		return reflect.Value{}, err
	}
	if len(args) == 0 {
		return reflect.Value{}, nil
	}
	return args[len(args)-1], nil
}

// funcs returns the bounded functions for one render: the guards bound to this
// budget and the safe replacements of the formatting and escaping built-ins.
func (b *stepBudget) funcs() map[string]any {
	fm := safeFuncs()
	fm[rangeGuardFunc] = b.rangeGuard
	fm[templateGuardFunc] = b.templateGuard
	return fm
}

// safeFuncs replaces the built-in functions whose output can be much larger
// than their input.
func safeFuncs() map[string]any {
	return map[string]any{
		"printf":   safePrintf,
		"print":    func(args ...any) (string, error) { return boundedCall(fmt.Sprint, args) },
		"println":  func(args ...any) (string, error) { return boundedCall(fmt.Sprintln, args) },
		"html":     func(args ...any) (string, error) { return boundedCall(template.HTMLEscaper, args) },
		"js":       func(args ...any) (string, error) { return boundedCall(template.JSEscaper, args) },
		"urlquery": func(args ...any) (string, error) { return boundedCall(template.URLQueryEscaper, args) },
	}
}

func boundedCall(fn func(...any) string, args []any) (string, error) {
	if err := checkFuncInput(args); err != nil {
		return "", err
	}
	return fn(args...), nil
}

func safePrintf(format string, args ...any) (string, error) {
	if err := checkFuncInput(append([]any{format}, args...)); err != nil {
		return "", err
	}
	if err := checkFormat(format); err != nil {
		return "", err
	}
	return fmt.Sprintf(format, args...), nil
}

// checkFuncInput refuses string input larger than maxFuncInputBytes in total.
func checkFuncInput(args []any) error {
	total := 0
	for _, arg := range args {
		v := reflect.ValueOf(arg)
		if v.Kind() == reflect.String {
			total += v.Len()
		}
	}
	if total > maxFuncInputBytes {
		return fmt.Errorf("%w: the limit is %d bytes", ErrFunctionInputTooLarge, maxFuncInputBytes)
	}
	return nil
}

// checkFormat refuses printf widths and precisions above maxFormatWidth and
// widths or precisions taken from arguments (*).
func checkFormat(format string) error {
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		number := 0
	verb:
		for i++; i < len(format); i++ {
			switch c := format[i]; {
			case c == '*':
				return fmt.Errorf("%w: * widths and precisions are not supported", ErrFormatTooWide)
			case c >= '0' && c <= '9':
				number = number*10 + int(c-'0')
				if number > maxFormatWidth {
					return fmt.Errorf("%w: the limit is %d", ErrFormatTooWide, maxFormatWidth)
				}
			case c == '.' || c == '+' || c == '-' || c == '#' || c == ' ' || c == '[' || c == ']':
				number = 0
			default:
				break verb
			}
		}
	}
	return nil
}

// guardTrees adds the step guards to every range and {{template}} call of the
// parsed trees. It must run before the first Execute (html/template escapes the
// trees then).
func guardTrees(trees []*parse.Tree) {
	for _, tree := range trees {
		if tree == nil || tree.Root == nil {
			continue
		}
		walkTree(tree.Root, func(node parse.Node) {
			switch n := node.(type) {
			case *parse.RangeNode:
				n.Pipe.Cmds = append(n.Pipe.Cmds, guardCommand(tree, n.Pos, rangeGuardFunc))
			case *parse.TemplateNode:
				if n.Pipe == nil {
					n.Pipe = &parse.PipeNode{NodeType: parse.NodePipe, Pos: n.Pos}
				}
				n.Pipe.Cmds = append(n.Pipe.Cmds, guardCommand(tree, n.Pos, templateGuardFunc))
			}
		})
	}
}

func guardCommand(tree *parse.Tree, pos parse.Pos, fn string) *parse.CommandNode {
	ident := parse.NewIdentifier(fn).SetTree(tree).SetPos(pos)
	return &parse.CommandNode{NodeType: parse.NodeCommand, Pos: pos, Args: []parse.Node{ident}}
}

// parseTextBounded parses a text/template with the step guards of budget.
func parseTextBounded(name, body string, budget *stepBudget) (*template.Template, error) {
	tmpl, err := template.New(name).Funcs(budget.funcs()).Parse(body)
	if err != nil {
		return nil, err
	}
	trees := make([]*parse.Tree, 0, len(tmpl.Templates()))
	for _, t := range tmpl.Templates() {
		trees = append(trees, t.Tree)
	}
	guardTrees(trees)
	return tmpl, nil
}

// parseHTMLBounded parses an html/template with the step guards of budget.
func parseHTMLBounded(name, body string, budget *stepBudget) (*htmltemplate.Template, error) {
	tmpl, err := htmltemplate.New(name).Funcs(budget.funcs()).Parse(body)
	if err != nil {
		return nil, err
	}
	trees := make([]*parse.Tree, 0, len(tmpl.Templates()))
	for _, t := range tmpl.Templates() {
		trees = append(trees, t.Tree)
	}
	guardTrees(trees)
	return tmpl, nil
}

func newStepBudget() *stepBudget { return &stepBudget{left: MaxTemplateSteps} }
