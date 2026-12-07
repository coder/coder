package chatd

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"cel.dev/cel-go/cel"
	celast "cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"
	"cel.dev/cel-go/interpreter"
	"golang.org/x/xerrors"
)

// flowExpr is one compiled CEL expression of a flow. where names its
// place in the flow, as in the check errors.
type flowExpr struct {
	where string
	env   *cel.Env
	ast   *cel.Ast
	prg   cel.Program
}

// eval runs the expression. After a failure it runs the expression a
// second time with a trace, so the error names the line:column, the
// operation and the runtime types where it failed. CEL is pure, so the
// second run fails in the same place.
func (e *flowExpr) eval(ctx context.Context, vars map[string]any) (ref.Val, error) {
	out, _, err := e.prg.ContextEval(ctx, vars)
	if err == nil {
		return out, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, xerrors.Errorf("%s: %s", e.where, e.explain(vars, err))
}

// explain describes a failed evaluation. Without a trace result it
// returns the CEL error as is.
func (e *flowExpr) explain(vars map[string]any, err error) string {
	if _, ok := errors.AsType[interpreter.EvalCancelledError](err); ok {
		return err.Error() // the cost limit, not a fault at one node
	}
	trace := newCelTrace(e.ast.NativeRep())
	// The trace program has no cost limit and no interrupt checks. It
	// repeats the work of the run that just failed within the limit.
	prg, perr := e.env.Program(e.ast, cel.CustomDecoratorV2(trace.decorate))
	if perr != nil {
		return err.Error()
	}
	_, _, traced := prg.Eval(vars)
	celErr, ok := errors.AsType[*types.Err](traced)
	if !ok {
		return err.Error()
	}
	origin, ok := trace.origin(celErr)
	if !ok {
		return err.Error()
	}
	return trace.describe(origin, celErr)
}

// celTrace records one evaluation: the latest value of every node, and
// the node where each error first appeared. Errors pass up unchanged
// from the node that made them, so the first node that returns an error
// is its origin, also when a later loop iteration overwrites the values.
type celTrace struct {
	exprs   map[int64]celast.Expr
	parents map[int64]int64
	info    *celast.SourceInfo
	values  map[int64]ref.Val
	origins map[error]celOrigin
}

// celOrigin is the node where an error appeared.
type celOrigin struct {
	id       int64
	recv     ref.Val   // a failed field or index access: the object it read
	operands []ref.Val // the values of the operands then; nil is unknown
}

func newCelTrace(a *celast.AST) *celTrace {
	t := &celTrace{
		exprs:   map[int64]celast.Expr{},
		parents: map[int64]int64{},
		info:    a.SourceInfo(),
		values:  map[int64]ref.Val{},
		origins: map[error]celOrigin{},
	}
	var walk func(e celast.Expr)
	walk = func(e celast.Expr) {
		t.exprs[e.ID()] = e
		for _, child := range celChildren(e) {
			t.parents[child.ID()] = e.ID()
			walk(child)
		}
	}
	walk(a.Expr())
	return t
}

// celChildren returns the sub-expressions of e in evaluation order.
func celChildren(e celast.Expr) []celast.Expr {
	switch e.Kind() {
	case celast.CallKind:
		call := e.AsCall()
		if call.IsMemberFunction() {
			return append([]celast.Expr{call.Target()}, call.Args()...)
		}
		return call.Args()
	case celast.SelectKind:
		return []celast.Expr{e.AsSelect().Operand()}
	case celast.ListKind:
		return e.AsList().Elements()
	case celast.MapKind:
		var out []celast.Expr
		for _, entry := range e.AsMap().Entries() {
			out = append(out, entry.AsMapEntry().Key(), entry.AsMapEntry().Value())
		}
		return out
	case celast.StructKind:
		var out []celast.Expr
		for _, field := range e.AsStruct().Fields() {
			out = append(out, field.AsStructField().Value())
		}
		return out
	case celast.ComprehensionKind:
		c := e.AsComprehension()
		return []celast.Expr{c.IterRange(), c.AccuInit(), c.LoopCondition(), c.LoopStep(), c.Result()}
	default:
		return nil
	}
}

// celOperands returns the sub-expressions whose values explain a failure
// at e: the iteration range of a comprehension, else every child.
func celOperands(e celast.Expr) []celast.Expr {
	if e.Kind() == celast.ComprehensionKind {
		return []celast.Expr{e.AsComprehension().IterRange()}
	}
	return celChildren(e)
}

func (t *celTrace) observe(id int64, val ref.Val) {
	t.values[id] = val
	if err, ok := val.(*types.Err); ok {
		t.record(err, id, nil)
	}
}

// record keeps the first node that returned err. A qualifier error
// reaches its attribute wrapped in a *types.Err, so an error whose
// unwrapped error has an origin keeps that origin.
func (t *celTrace) record(err error, id int64, recv ref.Val) {
	if _, ok := t.lookup(err); ok || !pointerError(err) {
		return
	}
	var operands []ref.Val
	if e, ok := t.exprs[id]; ok {
		for _, op := range celOperands(e) {
			val, seen := t.values[op.ID()]
			if !seen && op.Kind() == celast.LiteralKind {
				val = op.AsLiteral() // constants are not traced
			}
			operands = append(operands, val)
		}
	}
	t.origins[err] = celOrigin{id: id, recv: recv, operands: operands}
}

func (t *celTrace) lookup(err error) (celOrigin, bool) {
	if o, ok := t.origins[err]; ok {
		return o, true
	}
	if inner := errors.Unwrap(err); inner != nil && pointerError(inner) {
		o, ok := t.origins[inner]
		return o, ok
	}
	return celOrigin{}, false
}

func (t *celTrace) origin(err *types.Err) (celOrigin, bool) {
	o, ok := t.lookup(err)
	if !ok {
		return celOrigin{}, false
	}
	_, known := t.exprs[o.id]
	return o, known
}

// pointerError reports whether err can be a map key. Only pointers are
// safe: a struct error can hold a value that does not hash.
func pointerError(err error) bool {
	return reflect.TypeOf(err).Kind() == reflect.Pointer
}

// decorate wraps every node except constants, which cannot fail. An
// attribute keeps the InterpretableAttribute interface, because the
// planner adds field and index qualifiers to it.
func (t *celTrace) decorate(i interpreter.InterpretableV2) (interpreter.InterpretableV2, error) {
	switch inst := i.(type) {
	case *celTraceNode, *celTraceAttr, interpreter.InterpretableConst:
		return i, nil
	case interpreter.InterpretableAttribute:
		return &celTraceAttr{InterpretableAttribute: inst, trace: t}, nil
	default:
		return &celTraceNode{InterpretableV2: i, trace: t}, nil
	}
}

type celTraceNode struct {
	interpreter.InterpretableV2
	trace *celTrace
}

func (n *celTraceNode) Exec(frame *interpreter.ExecutionFrame) ref.Val {
	val := n.InterpretableV2.Exec(frame)
	n.trace.observe(n.ID(), val)
	return val
}

func (n *celTraceNode) Eval(vars interpreter.Activation) ref.Val {
	return n.Exec(interpreter.AsFrame(vars))
}

type celTraceAttr struct {
	interpreter.InterpretableAttribute
	trace *celTrace
}

func (a *celTraceAttr) Exec(frame *interpreter.ExecutionFrame) ref.Val {
	val := a.InterpretableAttribute.Exec(frame)
	a.trace.observe(a.ID(), val)
	return val
}

func (a *celTraceAttr) Eval(vars interpreter.Activation) ref.Val {
	return a.Exec(interpreter.AsFrame(vars))
}

// AddQualifier wraps the qualifier, so a failed field or index access
// names its own node and the object it read.
func (a *celTraceAttr) AddQualifier(q interpreter.Qualifier) (interpreter.Attribute, error) {
	qual := celTraceQual{trace: a.trace, adapter: a.Adapter()}
	var wrapped interpreter.Qualifier
	if cq, ok := q.(interpreter.ConstantQualifier); ok {
		// Presence tests need the constant qualifier interface.
		wrapped = &celTraceConstQual{ConstantQualifier: cq, celTraceQual: qual}
	} else {
		wrapped = &celTraceAnyQual{Qualifier: q, celTraceQual: qual}
	}
	_, err := a.InterpretableAttribute.AddQualifier(wrapped)
	return a, err
}

type celTraceQual struct {
	trace   *celTrace
	adapter types.Adapter
}

func (q celTraceQual) failed(id int64, obj any, err error) {
	if err != nil {
		q.trace.record(err, id, q.adapter.NativeToValue(obj))
	}
}

type celTraceConstQual struct {
	interpreter.ConstantQualifier
	celTraceQual
}

func (q *celTraceConstQual) Qualify(vars interpreter.Activation, obj any) (any, error) {
	out, err := q.ConstantQualifier.Qualify(vars, obj)
	q.failed(q.ID(), obj, err)
	return out, err
}

func (q *celTraceConstQual) QualifyIfPresent(vars interpreter.Activation, obj any, presenceOnly bool) (any, bool, error) {
	out, present, err := q.ConstantQualifier.QualifyIfPresent(vars, obj, presenceOnly)
	q.failed(q.ID(), obj, err)
	return out, present, err
}

type celTraceAnyQual struct {
	interpreter.Qualifier
	celTraceQual
}

func (q *celTraceAnyQual) Qualify(vars interpreter.Activation, obj any) (any, error) {
	out, err := q.Qualifier.Qualify(vars, obj)
	q.failed(q.ID(), obj, err)
	return out, err
}

func (q *celTraceAnyQual) QualifyIfPresent(vars interpreter.Activation, obj any, presenceOnly bool) (any, bool, error) {
	out, present, err := q.Qualifier.QualifyIfPresent(vars, obj, presenceOnly)
	q.failed(q.ID(), obj, err)
	return out, present, err
}

// celMacroRoles maps a macro to its arguments that must return one type.
// arg counts the macro arguments from the end: 1 is the last one.
var celMacroRoles = map[string][]struct {
	role string
	argc int // the argument count of the form; 0 is any
	arg  int
	want string // a CEL type name
}{
	"all":               {{"predicate", 0, 1, "bool"}},
	"exists":            {{"predicate", 0, 1, "bool"}},
	"exists_one":        {{"predicate", 0, 1, "bool"}},
	"existsOne":         {{"predicate", 0, 1, "bool"}},
	"filter":            {{"predicate", 0, 1, "bool"}},
	"map":               {{"filter", 3, 2, "bool"}},
	"transformList":     {{"filter", 4, 2, "bool"}},
	"transformMap":      {{"filter", 4, 2, "bool"}},
	"transformMapEntry": {{"filter", 4, 2, "bool"}, {"transform", 0, 1, "map"}},
}

// describe returns "line:column: cause" for the error err that appeared
// at origin.
func (t *celTrace) describe(origin celOrigin, err *types.Err) string {
	msg := err.Error()
	if strings.HasPrefix(msg, "no such overload") {
		msg = "no such overload" // the cause names the function and types
	}
	e := t.exprs[origin.id]
	macro, call, ok := t.macroOf(origin.id)
	if !ok {
		if e.Kind() == celast.CallKind && e.AsCall().FunctionName() == operators.Conditional &&
			origin.operands[0] != nil && celTypeName(origin.operands[0]) != "bool" {
			return fmt.Sprintf("%s: the condition of ?: must be bool, got %s", t.location(origin.id), celTypeName(origin.operands[0]))
		}
		return fmt.Sprintf("%s: %s: %s", t.location(origin.id), t.operation(e, origin), msg)
	}
	// The macro made this node, so name the macro argument that caused
	// the failure.
	name := call.AsCall().FunctionName()
	args := call.AsCall().Args()
	operand := func(arg celast.Expr) (ref.Val, bool) {
		for i, op := range celOperands(e) {
			if op.ID() == arg.ID() && i < len(origin.operands) && origin.operands[i] != nil {
				return origin.operands[i], true
			}
		}
		return nil, false
	}
	for _, r := range celMacroRoles[name] {
		if (r.argc != 0 && r.argc != len(args)) || r.arg > len(args) {
			continue
		}
		arg := args[len(args)-r.arg]
		if got, ok := operand(arg); ok && celTypeName(got) != r.want {
			want := r.want
			if want == "map" {
				want = "a map"
			}
			return fmt.Sprintf("%s: the %s of %s must return %s, got %s", t.location(arg.ID()), r.role, name, want, celTypeName(got))
		}
	}
	if e.Kind() == celast.ComprehensionKind {
		target := e.AsComprehension().IterRange()
		if got, ok := operand(target); ok {
			return fmt.Sprintf("%s: %s needs a list or a map, got %s", t.location(target.ID()), name, celTypeName(got))
		}
	}
	return fmt.Sprintf("%s: %s: %s", t.location(macro), name, msg)
}

// macroOf returns the comprehension and the macro call of the macro that
// made the node id. ok is false when the source wrote the node, also
// inside a macro argument.
func (t *celTrace) macroOf(id int64) (comprehension int64, call celast.Expr, ok bool) {
	macros := t.info.MacroCalls()
	var path []int64
	for cur := id; ; {
		if call, found := macros[cur]; found && t.exprs[cur].Kind() == celast.ComprehensionKind {
			written := append([]celast.Expr{call.AsCall().Target()}, call.AsCall().Args()...)
			for _, arg := range written {
				if arg != nil && slices.Contains(path, arg.ID()) {
					return 0, nil, false
				}
			}
			return cur, call, true
		}
		path = append(path, cur)
		parent, found := t.parents[cur]
		if !found {
			return 0, nil, false
		}
		cur = parent
	}
}

// operation names the operation at e with the runtime types of its
// operands, for example "string + int" or "null.bugs".
func (*celTrace) operation(e celast.Expr, origin celOrigin) string {
	typeOf := func(i int) string {
		if i == 0 && origin.recv != nil {
			return celTypeName(origin.recv)
		}
		if i < len(origin.operands) && origin.operands[i] != nil {
			return celTypeName(origin.operands[i])
		}
		return "_"
	}
	switch e.Kind() {
	case celast.SelectKind:
		return fmt.Sprintf("%s.%s", typeOf(0), e.AsSelect().FieldName())
	case celast.CallKind:
	default:
		return celKindName(e.Kind())
	}
	call := e.AsCall()
	fn := call.FunctionName()
	n := len(call.Args())
	if call.IsMemberFunction() {
		n++
	}
	names := make([]string, n)
	for i := range names {
		names[i] = typeOf(i)
	}
	switch fn {
	case operators.Index, operators.OptIndex:
		return fmt.Sprintf("%s[%s]", names[0], names[1])
	case operators.OptSelect:
		return fmt.Sprintf("%s.?%s", names[0], celLiteralText(call.Args()[1]))
	case operators.Conditional:
		return fmt.Sprintf("%s ? _ : _", names[0])
	}
	if op, ok := operators.FindReverse(fn); ok && op != "" {
		if n == 1 {
			return op + names[0]
		}
		return strings.Join(names, " "+op+" ")
	}
	if call.IsMemberFunction() {
		return fmt.Sprintf("%s.%s(%s)", names[0], fn, strings.Join(names[1:], ", "))
	}
	return fmt.Sprintf("%s(%s)", fn, strings.Join(names, ", "))
}

func (t *celTrace) location(id int64) string {
	loc := t.info.GetStartLocation(id)
	if loc.Line() <= 0 {
		return "?:?"
	}
	return fmt.Sprintf("%d:%d", loc.Line(), loc.Column()+1)
}

func celLiteralText(e celast.Expr) string {
	if e.Kind() == celast.LiteralKind {
		if s, ok := e.AsLiteral().(types.String); ok {
			return string(s)
		}
	}
	return "_"
}

func celKindName(k celast.ExprKind) string {
	switch k {
	case celast.ListKind:
		return "list"
	case celast.MapKind:
		return "map"
	case celast.StructKind:
		return "message"
	case celast.ComprehensionKind:
		return "comprehension"
	case celast.IdentKind:
		return "identifier"
	default:
		return "expression"
	}
}

// celTypeName is the CEL type name of v, with null for null_type.
func celTypeName(v ref.Val) string {
	if v == types.NullValue {
		return "null"
	}
	return v.Type().TypeName()
}
