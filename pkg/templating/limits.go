package templating

import (
	"errors"
	"fmt"
	htmltemplate "html/template"
	"io"
	"reflect"
	"slices"
	"text/template"
	"text/template/parse"
	"time"
)

// Render limits. A template's source size does not bound what it renders or
// how long it runs: a loop ({{range N}}, nested ranges over payload lists),
// templates that call each other, or functions such as printf that build large
// strings into variables can do unbounded work from a few bytes, without
// writing anything. Every render here has its own budget:
//
//   - output goes through a writer that stops execution at the cap for that kind
//     of output;
//   - every iteration of a range and every {{template}} call costs a step
//     (a guard runs at the start of each range body);
//   - every action that writes a value charges the value's size before
//     html/template escapes it;
//   - every function call charges the size of its arguments, and printf, print,
//     println, html, js and urlquery charge the size of what they return, to a
//     work budget in bytes; they also refuse oversized string input, and printf
//     refuses large widths and precisions, so one call cannot allocate far more
//     than it is given;
//   - every step and every charge checks a wall-clock deadline.
const (
	// MaxRenderedBodyBytes bounds a rendered template body of any type.
	MaxRenderedBodyBytes = 1 << 20
	// MaxRenderedSubjectBytes bounds a rendered subject.
	MaxRenderedSubjectBytes = 4 << 10
	// MaxLayoutRenderedBytes bounds a layout's own rendered html, without the body.
	MaxLayoutRenderedBytes = 256 << 10
	// MaxLayoutTextRenderedBytes bounds a rendered text header or footer.
	MaxLayoutTextRenderedBytes = 4 << 10
	// MaxTemplateSteps bounds the range iterations and template calls of one render.
	MaxTemplateSteps = 100_000
	// MaxRenderWorkBytes bounds the bytes one render passes to and gets back from
	// template functions.
	MaxRenderWorkBytes = 32 << 20
	// MaxRenderDuration bounds how long one render runs.
	MaxRenderDuration = 2 * time.Second
	// SubjectKind is the template kind of a subject; it renders as text.
	SubjectKind = "subject"

	// maxFuncInputBytes bounds the string input of one call to a formatting or
	// escaping function; its output is at most a small multiple of its input.
	maxFuncInputBytes = 256 << 10
	// collectionElementBytes is what each element of a list or map passed to a
	// function is charged, an estimate of its formatted size.
	collectionElementBytes = 16
	// maxFormatWidth bounds a printf width or precision.
	maxFormatWidth = 1000

	stepGuardFunc     = "_render_step"
	templateGuardFunc = "_render_template_guard"
	chargeFunc        = "_render_charge"
)

var (
	// ErrOutputTooLarge is returned when a render exceeds its output cap.
	ErrOutputTooLarge = errors.New("rendered output is too large")
	// ErrTooManySteps is returned when a render exceeds MaxTemplateSteps.
	ErrTooManySteps = errors.New("template runs too many loop iterations or template calls")
	// ErrTooMuchWork is returned when a render exceeds MaxRenderWorkBytes.
	ErrTooMuchWork = errors.New("template functions process too much data")
	// ErrRenderTooSlow is returned when a render runs past MaxRenderDuration.
	ErrRenderTooSlow = errors.New("template takes too long to render")
	// ErrFunctionInputTooLarge is returned when a function is given oversized input.
	ErrFunctionInputTooLarge = errors.New("function input is too large")
	// ErrFormatTooWide is returned for a printf width or precision above the limit.
	ErrFormatTooWide = errors.New("printf width or precision is too large")
)

// isLimitError reports whether err is a render stopped by one of the limits.
func isLimitError(err error) bool {
	for _, limit := range []error{ErrOutputTooLarge, ErrTooManySteps, ErrTooMuchWork, ErrRenderTooSlow,
		ErrFunctionInputTooLarge, ErrFormatTooWide} {
		if errors.Is(err, limit) {
			return true
		}
	}
	return false
}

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

// renderBudget is what one render may still spend. It is used by one goroutine
// (the one executing the template).
type renderBudget struct {
	steps    int
	work     int
	deadline time.Time
}

func newRenderBudget() *renderBudget {
	return &renderBudget{steps: MaxTemplateSteps, work: MaxRenderWorkBytes, deadline: time.Now().Add(MaxRenderDuration)}
}

func (b *renderBudget) checkTime() error {
	if time.Now().After(b.deadline) {
		return fmt.Errorf("%w: the limit is %s", ErrRenderTooSlow, MaxRenderDuration)
	}
	return nil
}

func (b *renderBudget) step() error {
	b.steps--
	if b.steps < 0 {
		return fmt.Errorf("%w: the limit is %d", ErrTooManySteps, MaxTemplateSteps)
	}
	return b.checkTime()
}

func (b *renderBudget) charge(n int) error {
	b.work -= n
	if b.work < 0 {
		return fmt.Errorf("%w: the limit is %d bytes", ErrTooMuchWork, MaxRenderWorkBytes)
	}
	return b.checkTime()
}

// stepGuard runs at the start of every range body: {{if _render_step}}{{end}}.
func (b *renderBudget) stepGuard() (bool, error) { return false, b.step() }

// templateGuard is appended to every {{template}} call's pipeline. It costs a
// step and passes the call's data through unchanged.
func (b *renderBudget) templateGuard(args ...reflect.Value) (reflect.Value, error) {
	if err := b.step(); err != nil {
		return reflect.Value{}, err
	}
	if len(args) == 0 {
		return reflect.Value{}, nil
	}
	return args[len(args)-1], nil
}

// chargeValue wraps every argument of a function call and every value piped
// into one. It charges the value's size and passes it through unchanged.
func (b *renderBudget) chargeValue(v reflect.Value) (reflect.Value, error) {
	return v, b.charge(valueSize(v))
}

// valueSize is what passing v to a function costs: a string's length, an
// estimate of a collection's formatted size, 1 for anything else.
func valueSize(v reflect.Value) int {
	for v.IsValid() && (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) {
		if v.IsNil() {
			return 1
		}
		v = v.Elem()
	}
	if !v.IsValid() {
		return 1
	}
	switch v.Kind() {
	case reflect.String:
		return max(v.Len(), 1)
	case reflect.Slice, reflect.Array, reflect.Map:
		// A function may format every element; charge an estimate of that up front.
		return max(v.Len()*collectionElementBytes, 1)
	default:
		return 1
	}
}

// funcs returns the functions of one render: the guards and the bounded
// replacements of the formatting and escaping built-ins, bound to this budget.
func (b *renderBudget) funcs() map[string]any {
	bounded := func(fn func(...any) string) func(...any) (string, error) {
		return func(args ...any) (string, error) {
			if err := checkFuncInput(args); err != nil {
				return "", err
			}
			out := fn(args...)
			return out, b.charge(len(out))
		}
	}
	return map[string]any{
		stepGuardFunc:     b.stepGuard,
		templateGuardFunc: b.templateGuard,
		chargeFunc:        b.chargeValue,
		"printf": func(format string, args ...any) (string, error) {
			if err := checkFuncInput(append([]any{format}, args...)); err != nil {
				return "", err
			}
			if err := checkFormat(format); err != nil {
				return "", err
			}
			out := fmt.Sprintf(format, args...)
			return out, b.charge(len(out))
		},
		"print":    bounded(fmt.Sprint),
		"println":  bounded(fmt.Sprintln),
		"html":     bounded(template.HTMLEscaper),
		"js":       bounded(template.JSEscaper),
		"urlquery": bounded(template.URLQueryEscaper),
	}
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

// guardTrees rewrites parsed trees so the budget applies: a step guard at the
// start of every range body, a guard on every {{template}} call, and a charge
// on every function argument and every value piped into a function. It must run
// before the first Execute (html/template escapes the trees then) and after any
// check of the trees' structure.
func guardTrees(trees []*parse.Tree) {
	for _, tree := range trees {
		if tree == nil || tree.Root == nil {
			continue
		}
		var pipes []*parse.PipeNode
		actions := map[*parse.PipeNode]bool{}
		var ranges []*parse.RangeNode
		var calls []*parse.TemplateNode
		walkTree(tree.Root, func(node parse.Node) {
			switch n := node.(type) {
			case *parse.PipeNode:
				pipes = append(pipes, n)
			case *parse.RangeNode:
				ranges = append(ranges, n)
			case *parse.TemplateNode:
				calls = append(calls, n)
			}
		})
		// walkTree reaches a pipeline through its parent node; collect those too.
		walkTree(tree.Root, func(node parse.Node) {
			switch n := node.(type) {
			case *parse.ActionNode:
				pipes = append(pipes, n.Pipe)
				actions[n.Pipe] = true
			case *parse.IfNode:
				pipes = append(pipes, n.Pipe)
			case *parse.WithNode:
				pipes = append(pipes, n.Pipe)
			case *parse.RangeNode:
				pipes = append(pipes, n.Pipe)
			case *parse.TemplateNode:
				pipes = append(pipes, n.Pipe)
			}
		})
		seen := map[*parse.PipeNode]bool{}
		for _, p := range pipes {
			if p == nil || seen[p] {
				continue
			}
			seen[p] = true
			chargePipe(tree, p, actions[p])
		}
		for _, r := range ranges {
			guard := &parse.IfNode{BranchNode: parse.BranchNode{
				NodeType: parse.NodeIf, Pos: r.Pos, Line: r.Line,
				Pipe: &parse.PipeNode{NodeType: parse.NodePipe, Pos: r.Pos, Line: r.Line,
					Cmds: []*parse.CommandNode{guardCommand(tree, r.Pos, stepGuardFunc)}},
				List: &parse.ListNode{NodeType: parse.NodeList, Pos: r.Pos},
			}}
			if r.List == nil {
				r.List = &parse.ListNode{NodeType: parse.NodeList, Pos: r.Pos}
			}
			r.List.Nodes = append([]parse.Node{guard}, r.List.Nodes...)
		}
		for _, c := range calls {
			if c.Pipe == nil {
				c.Pipe = &parse.PipeNode{NodeType: parse.NodePipe, Pos: c.Pos, Line: c.Line}
			}
			c.Pipe.Cmds = append(c.Pipe.Cmds, guardCommand(tree, c.Pos, templateGuardFunc))
		}
	}
}

// chargePipe wraps the non-literal arguments of every function call in the
// pipeline in a charge, and charges every value piped into a function.
//
// When the pipeline is an action that writes its value (output), the value is
// charged as well, before it is written: html/template escapes it afterwards,
// and some escapers (CSS values, attribute names) read all of it but write
// only ZgotmplZ, so the output cap alone would not bound them. The charge goes
// before a trailing html or urlquery, which html/template requires to be last.
//
// len, index and slice take constant time whatever their container's size, so
// their arguments are not charged.
func chargePipe(tree *parse.Tree, p *parse.PipeNode, output bool) {
	cmds := make([]*parse.CommandNode, 0, len(p.Cmds)*2+1)
	for i, cmd := range p.Cmds {
		name := callName(cmd)
		if i > 0 && !constantTimeFuncs[name] {
			// The previous command's result is the last argument of this one.
			cmds = append(cmds, guardCommand(tree, cmd.Pos, chargeFunc))
		}
		if name != "" && !constantTimeFuncs[name] {
			for j, arg := range cmd.Args[1:] {
				cmd.Args[j+1] = chargeArg(tree, arg)
			}
		}
		cmds = append(cmds, cmd)
	}
	if output && len(p.Decl) == 0 && len(cmds) > 0 {
		at := len(cmds)
		for at > 0 && predefinedEscapers[callName(cmds[at-1])] {
			at--
		}
		if at > 0 && callName(cmds[at-1]) != chargeFunc {
			cmds = slices.Insert(cmds, at, guardCommand(tree, p.Pos, chargeFunc))
		}
	}
	p.Cmds = cmds
}

// predefinedEscapers are the functions html/template requires at the end of a
// pipeline.
var predefinedEscapers = map[string]bool{"html": true, "urlquery": true}

// constantTimeFuncs do constant work whatever the size of their arguments.
var constantTimeFuncs = map[string]bool{"len": true, "index": true, "slice": true}

// callName is the function a command calls, or "" when it is not a call.
func callName(cmd *parse.CommandNode) string {
	if len(cmd.Args) == 0 {
		return ""
	}
	if ident, ok := cmd.Args[0].(*parse.IdentifierNode); ok {
		return ident.Ident
	}
	return ""
}

func chargeArg(tree *parse.Tree, arg parse.Node) parse.Node {
	switch arg.(type) {
	case *parse.FieldNode, *parse.VariableNode, *parse.ChainNode, *parse.PipeNode, *parse.DotNode:
	default:
		return arg // literals are bounded by the template's size
	}
	cmd := guardCommand(tree, arg.Position(), chargeFunc)
	cmd.Args = append(cmd.Args, arg)
	return &parse.PipeNode{NodeType: parse.NodePipe, Pos: arg.Position(), Cmds: []*parse.CommandNode{cmd}}
}

func guardCommand(tree *parse.Tree, pos parse.Pos, fn string) *parse.CommandNode {
	ident := parse.NewIdentifier(fn).SetTree(tree).SetPos(pos)
	return &parse.CommandNode{NodeType: parse.NodeCommand, Pos: pos, Args: []parse.Node{ident}}
}

// treesOf returns the parse trees of a template and those it defines.
func treesOf[T interface{ Templates() []T }](tmpl T, tree func(T) *parse.Tree) []*parse.Tree {
	list := tmpl.Templates()
	trees := make([]*parse.Tree, 0, len(list))
	for _, t := range list {
		trees = append(trees, tree(t))
	}
	return trees
}

// parseTextBounded parses a text/template for one render with budget and
// guards it.
func parseTextBounded(name, body string, budget *renderBudget) (*template.Template, error) {
	tmpl, err := template.New(name).Funcs(budget.funcs()).Parse(body)
	if err != nil {
		return nil, err
	}
	guardTrees(treesOf(tmpl, func(t *template.Template) *parse.Tree { return t.Tree }))
	return tmpl, nil
}

// parseHTMLBounded parses an html/template for one render with budget and
// guards it.
func parseHTMLBounded(name, body string, budget *renderBudget) (*htmltemplate.Template, error) {
	tmpl, err := htmltemplate.New(name).Funcs(budget.funcs()).Parse(body)
	if err != nil {
		return nil, err
	}
	guardTrees(treesOf(tmpl, func(t *htmltemplate.Template) *parse.Tree { return t.Tree }))
	return tmpl, nil
}
