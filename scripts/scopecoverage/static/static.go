// Package static derives, without running any code, the RBAC checks each REST
// handler can reach. It is the fallback source for the scope coverage matrix:
// checks recorded from the test suite are exact for the requests tests make,
// and this analysis fills in the handlers no test reaches.
//
// The analysis works on type-checked syntax. Every function gets a summary of
// the rbac.Authorizer calls it reaches through statically resolved callees and
// through database.Store calls, which are mapped onto the dbauthz querier. An
// action or object that comes from a parameter or type parameter stays
// symbolic in the summary and is substituted at each call site, which is how
// the generic dbauthz helpers (fetch, insert, update, deleteQ) resolve.
//
// Known limits, all of which over- or under-approximate rather than fail:
//   - Every branch of a handler counts, so the result is a superset of what
//     any one request needs.
//   - Router middleware is not followed, only the annotated handler.
//   - Calls through interfaces other than database.Store, and through
//     function values, are not followed.
//   - A check counts as made by a system subject only when the context passed
//     at a call site visibly comes from a dbauthz.As* call in that function.
package static

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"go/types"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
	"golang.org/x/xerrors"
)

const (
	modulePath  = "github.com/coder/coder/v2"
	rbacPkg     = modulePath + "/coderd/rbac"
	databasePkg = modulePath + "/coderd/database"
	dbauthzPkg  = modulePath + "/coderd/database/dbauthz"
	querierRecv = "(*" + dbauthzPkg + ".querier)."

	sinkAuthorize = "(" + rbacPkg + ".Authorizer).Authorize"
	sinkPrepare   = "(" + rbacPkg + ".Authorizer).Prepare"
)

// Check is one RBAC check a handler can reach.
type Check struct {
	Resource string `json:"resource"`
	Action   string `json:"action"`
	// System is true when the check runs under a dbauthz.As* context, so the
	// scope of the caller's API key does not limit it.
	System bool `json:"system,omitempty"`
	// Via names the dbauthz querier method the check comes from, or "direct"
	// for an authorizer call outside dbauthz.
	Via string `json:"via"`
}

// Operation is the analysis of one handler carrying a @Router annotation.
type Operation struct {
	Method  string  `json:"method"`
	Path    string  `json:"path"`
	Handler string  `json:"handler"`
	Pos     string  `json:"pos"`
	Checks  []Check `json:"checks"`
	// Unresolved lists checks whose action or resource could not be
	// determined. They mean the Checks list may be incomplete.
	Unresolved []string `json:"unresolved,omitempty"`
}

// Result is the output of Analyze.
type Result struct {
	Operations []Operation `json:"operations"`
	// Querier maps each dbauthz querier method to the checks it makes.
	Querier map[string][]Check `json:"querier"`
	// QuerierUnresolved maps querier methods to checks that could not be
	// resolved.
	QuerierUnresolved map[string][]string `json:"querier_unresolved,omitempty"`
}

// ref is an action or resource that is either known, or stands for a
// parameter or type parameter of the function being summarized.
type ref struct {
	consts    []string
	param     int
	typeParam int
	unknown   string
}

func constRef(values ...string) ref { return ref{consts: values, param: -1, typeParam: -1} }
func paramRef(i int) ref            { return ref{param: i, typeParam: -1} }
func typeParamRef(i int) ref        { return ref{param: -1, typeParam: i} }
func unknownRef(why string) ref     { return ref{param: -1, typeParam: -1, unknown: why} }

func (r ref) key() string {
	return fmt.Sprintf("%v|%d|%d|%s", r.consts, r.param, r.typeParam, r.unknown)
}

type symCheck struct {
	action   ref
	resource ref
	system   bool
	via      string
}

func (c symCheck) key() string {
	return fmt.Sprintf("%s#%s#%v#%s", c.action.key(), c.resource.key(), c.system, c.via)
}

type function struct {
	key  string
	decl *ast.FuncDecl
	obj  *types.Func
	pkg  *packages.Package

	// assigns maps a local variable to every expression assigned to it.
	assigns map[types.Object][]ast.Expr
	// systemAssigns maps a variable to the positions where it is assigned
	// the result of a dbauthz.As* call.
	systemAssigns map[types.Object][]token.Pos

	summary []symCheck
	state   int // 0 new, 1 in progress, 2 done
}

type analyzer struct {
	fset      *token.FileSet
	funcs     map[string]*function
	resources map[string]string // rbac.ResourceX variable name to type string
	typeRes   map[string][]string
	bodyRes   map[string][]string
	bodyBusy  map[string]bool
	root      string
}

var routerRE = regexp.MustCompile(`@Router\s+(\S+)\s+\[(\w+)\]`)

// Analyze loads the packages matching patterns from dir, the repository root,
// and returns the checks reachable from every annotated handler.
func Analyze(dir string, patterns ...string) (*Result, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, xerrors.Errorf("resolve %q: %w", dir, err)
	}
	cfg := &packages.Config{
		Dir: dir,
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles |
			packages.NeedImports | packages.NeedTypes | packages.NeedTypesSizes |
			packages.NeedSyntax | packages.NeedTypesInfo,
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, xerrors.Errorf("load packages: %w", err)
	}
	if len(pkgs) == 0 {
		return nil, xerrors.New("no packages matched")
	}

	a := &analyzer{
		fset:      pkgs[0].Fset,
		funcs:     make(map[string]*function),
		resources: make(map[string]string),
		typeRes:   make(map[string][]string),
		bodyRes:   make(map[string][]string),
		bodyBusy:  make(map[string]bool),
		root:      dir,
	}
	for _, pkg := range pkgs {
		if len(pkg.Errors) > 0 {
			return nil, xerrors.Errorf("package %s: %v", pkg.PkgPath, pkg.Errors[0])
		}
		a.index(pkg)
	}
	if len(a.resources) == 0 {
		return nil, xerrors.Errorf("no rbac.Resource* variables found; is %s in the patterns?", rbacPkg)
	}

	result := &Result{
		Querier:           make(map[string][]Check),
		QuerierUnresolved: make(map[string][]string),
	}
	for key, fn := range a.funcs {
		if !strings.HasPrefix(key, querierRecv) || !fn.obj.Exported() {
			continue
		}
		checks, unresolved := concrete(a.summarize(fn), fn.obj.Name())
		result.Querier[fn.obj.Name()] = checks
		if len(unresolved) > 0 {
			result.QuerierUnresolved[fn.obj.Name()] = unresolved
		}
	}

	for _, fn := range a.funcs {
		if fn.decl.Doc == nil {
			continue
		}
		for _, match := range routerRE.FindAllStringSubmatch(fn.decl.Doc.Text(), -1) {
			checks, unresolved := concrete(a.summarize(fn), "direct")
			result.Operations = append(result.Operations, Operation{
				Method:     strings.ToLower(match[2]),
				Path:       match[1],
				Handler:    shortName(fn.key),
				Pos:        a.pos(fn.decl.Pos()),
				Checks:     checks,
				Unresolved: unresolved,
			})
		}
	}
	sort.Slice(result.Operations, func(i, j int) bool {
		if result.Operations[i].Path != result.Operations[j].Path {
			return result.Operations[i].Path < result.Operations[j].Path
		}
		return result.Operations[i].Method < result.Operations[j].Method
	})
	return result, nil
}

func shortName(key string) string {
	return strings.ReplaceAll(key, modulePath+"/", "")
}

func (a *analyzer) pos(p token.Pos) string {
	position := a.fset.Position(p)
	rel, err := filepath.Rel(a.root, position.Filename)
	if err != nil {
		rel = position.Filename
	}
	return fmt.Sprintf("%s:%d", filepath.ToSlash(rel), position.Line)
}

func (a *analyzer) index(pkg *packages.Package) {
	for _, file := range pkg.Syntax {
		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				obj, ok := pkg.TypesInfo.Defs[decl.Name].(*types.Func)
				if !ok || decl.Body == nil {
					continue
				}
				a.funcs[obj.FullName()] = &function{key: obj.FullName(), decl: decl, obj: obj, pkg: pkg}
			case *ast.GenDecl:
				if pkg.PkgPath != rbacPkg || decl.Tok != token.VAR {
					continue
				}
				a.indexResources(decl)
			}
		}
	}
}

// indexResources records `ResourceX = Object{Type: "x"}` declarations.
func (a *analyzer) indexResources(decl *ast.GenDecl) {
	for _, spec := range decl.Specs {
		vs, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, name := range vs.Names {
			if !strings.HasPrefix(name.Name, "Resource") || i >= len(vs.Values) {
				continue
			}
			lit, ok := vs.Values[i].(*ast.CompositeLit)
			if !ok {
				continue
			}
			for _, elt := range lit.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if key, ok := kv.Key.(*ast.Ident); !ok || key.Name != "Type" {
					continue
				}
				if value, ok := kv.Value.(*ast.BasicLit); ok && value.Kind == token.STRING {
					a.resources[name.Name] = strings.Trim(value.Value, "\"`")
				}
			}
		}
	}
}

// concrete turns a finished summary into checks, reporting anything that is
// still symbolic or unknown as unresolved.
func concrete(summary []symCheck, defaultVia string) ([]Check, []string) {
	seen := make(map[Check]struct{})
	unresolvedSet := make(map[string]struct{})
	for _, c := range summary {
		if len(c.action.consts) == 0 || len(c.resource.consts) == 0 {
			why := c.action.unknown
			if why == "" {
				why = c.resource.unknown
			}
			if why == "" {
				why = "action or resource depends on a parameter"
			}
			if c.via != "" {
				why = c.via + ": " + why
			}
			unresolvedSet[why] = struct{}{}
			continue
		}
		via := c.via
		if via == "" {
			via = defaultVia
		}
		for _, action := range c.action.consts {
			for _, resource := range c.resource.consts {
				seen[Check{Resource: resource, Action: action, System: c.system, Via: via}] = struct{}{}
			}
		}
	}
	checks := make([]Check, 0, len(seen))
	for c := range seen {
		checks = append(checks, c)
	}
	sort.Slice(checks, func(i, j int) bool {
		x, y := checks[i], checks[j]
		if x.Resource != y.Resource {
			return x.Resource < y.Resource
		}
		if x.Action != y.Action {
			return x.Action < y.Action
		}
		if x.System != y.System {
			return !x.System
		}
		return x.Via < y.Via
	})
	unresolved := make([]string, 0, len(unresolvedSet))
	for why := range unresolvedSet {
		unresolved = append(unresolved, why)
	}
	sort.Strings(unresolved)
	return checks, unresolved
}

func (a *analyzer) summarize(fn *function) []symCheck {
	switch fn.state {
	case 2:
		return fn.summary
	case 1:
		// Recursion: the checks of the cycle are already being collected by
		// the frame that started it.
		return nil
	}
	fn.state = 1
	a.collectAssigns(fn)

	seen := make(map[string]struct{})
	add := func(c symCheck) {
		if _, ok := seen[c.key()]; ok {
			return
		}
		seen[c.key()] = struct{}{}
		fn.summary = append(fn.summary, c)
	}

	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		callee, ok := typeutil.Callee(fn.pkg.TypesInfo, call).(*types.Func)
		if !ok {
			return true
		}
		callee = callee.Origin()
		system := a.systemCall(fn, call)

		switch callee.FullName() {
		case sinkAuthorize:
			if len(call.Args) == 4 {
				add(symCheck{action: a.action(fn, call.Args[2]), resource: a.resource(fn, call.Args[3], 0), system: system})
			}
			return true
		case sinkPrepare:
			if len(call.Args) == 4 {
				add(symCheck{action: a.action(fn, call.Args[2]), resource: a.resource(fn, call.Args[3], 0), system: system})
			}
			return true
		}

		var (
			target *function
			via    string
		)
		sig, _ := callee.Type().(*types.Signature)
		if sig != nil && sig.Recv() != nil && types.IsInterface(sig.Recv().Type()) {
			// Only database.Store calls are followed through an interface,
			// and never from dbauthz itself, where the store is the
			// unwrapped one.
			if callee.Pkg() == nil || callee.Pkg().Path() != databasePkg || fn.pkg.PkgPath == dbauthzPkg {
				return true
			}
			target = a.funcs[querierRecv+callee.Name()]
			via = callee.Name()
		} else {
			target = a.funcs[callee.FullName()]
		}
		if target == nil {
			return true
		}

		typeArgs := a.typeArgs(fn, call)
		for _, c := range a.summarize(target) {
			out := symCheck{system: c.system || system, via: c.via}
			if out.via == "" {
				out.via = via
			}
			out.action = a.substituteAction(fn, call, c.action)
			out.resource = a.substituteResource(fn, call, typeArgs, c.resource)
			add(out)
		}
		return true
	})

	fn.state = 2
	return fn.summary
}

// substituteAction rewrites a callee's symbolic action in terms of the caller.
func (a *analyzer) substituteAction(fn *function, call *ast.CallExpr, r ref) ref {
	if r.param < 0 {
		return r
	}
	if r.param >= len(call.Args) {
		return unknownRef("argument not passed at " + a.pos(call.Pos()))
	}
	return a.action(fn, call.Args[r.param])
}

// substituteResource rewrites a callee's symbolic resource in terms of the
// caller.
func (a *analyzer) substituteResource(fn *function, call *ast.CallExpr, typeArgs []types.Type, r ref) ref {
	switch {
	case r.param >= 0:
		if r.param >= len(call.Args) {
			return unknownRef("argument not passed at " + a.pos(call.Pos()))
		}
		return a.resource(fn, call.Args[r.param], 0)
	case r.typeParam >= 0:
		if r.typeParam >= len(typeArgs) {
			return unknownRef("type argument not resolved at " + a.pos(call.Pos()))
		}
		return a.resourceOfType(fn, typeArgs[r.typeParam], a.pos(call.Pos()))
	}
	return r
}

// typeArgs returns the type arguments of a call to a generic function.
func (*analyzer) typeArgs(fn *function, call *ast.CallExpr) []types.Type {
	fun := ast.Unparen(call.Fun)
	switch f := fun.(type) {
	case *ast.IndexExpr:
		fun = f.X
	case *ast.IndexListExpr:
		fun = f.X
	}
	var id *ast.Ident
	switch f := fun.(type) {
	case *ast.Ident:
		id = f
	case *ast.SelectorExpr:
		id = f.Sel
	}
	if id == nil {
		return nil
	}
	inst, ok := fn.pkg.TypesInfo.Instances[id]
	if !ok {
		return nil
	}
	args := make([]types.Type, inst.TypeArgs.Len())
	for i := range args {
		args[i] = inst.TypeArgs.At(i)
	}
	return args
}

func (*analyzer) collectAssigns(fn *function) {
	fn.assigns = make(map[types.Object][]ast.Expr)
	fn.systemAssigns = make(map[types.Object][]token.Pos)
	info := fn.pkg.TypesInfo
	record := func(lhs ast.Expr, rhs ast.Expr) {
		id, ok := lhs.(*ast.Ident)
		if !ok {
			return
		}
		obj := info.ObjectOf(id)
		if obj == nil {
			return
		}
		fn.assigns[obj] = append(fn.assigns[obj], rhs)
		if isSystemContext(info, rhs) {
			fn.systemAssigns[obj] = append(fn.systemAssigns[obj], rhs.Pos())
		}
	}
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			if len(n.Lhs) == len(n.Rhs) {
				for i := range n.Lhs {
					record(n.Lhs[i], n.Rhs[i])
				}
			} else if len(n.Rhs) == 1 && len(n.Lhs) > 1 {
				// `v, err := f()`: only the first result is tracked.
				record(n.Lhs[0], n.Rhs[0])
			}
		case *ast.ValueSpec:
			if len(n.Names) == len(n.Values) {
				for i := range n.Names {
					record(n.Names[i], n.Values[i])
				}
			}
		}
		return true
	})
}

// isSystemContext reports whether expr is a dbauthz.As* call, which replaces
// the actor on a context.
func isSystemContext(info *types.Info, expr ast.Expr) bool {
	call, ok := ast.Unparen(expr).(*ast.CallExpr)
	if !ok {
		return false
	}
	callee, ok := typeutil.Callee(info, call).(*types.Func)
	if !ok || callee.Pkg() == nil || callee.Pkg().Path() != dbauthzPkg {
		return false
	}
	sig, _ := callee.Type().(*types.Signature)
	return sig != nil && sig.Recv() == nil && strings.HasPrefix(callee.Name(), "As")
}

// systemCall reports whether any argument of call is a context whose actor
// was replaced earlier in fn.
func (*analyzer) systemCall(fn *function, call *ast.CallExpr) bool {
	info := fn.pkg.TypesInfo
	for _, arg := range call.Args {
		if isSystemContext(info, arg) {
			return true
		}
		id, ok := ast.Unparen(arg).(*ast.Ident)
		if !ok {
			continue
		}
		for _, pos := range fn.systemAssigns[info.ObjectOf(id)] {
			if pos < call.Pos() {
				return true
			}
		}
	}
	return false
}

// paramIndex returns the position of obj among fn's parameters, or -1.
func paramIndex(fn *function, obj types.Object) int {
	sig, ok := fn.obj.Type().(*types.Signature)
	if !ok {
		return -1
	}
	for i := 0; i < sig.Params().Len(); i++ {
		if sig.Params().At(i) == obj {
			return i
		}
	}
	return -1
}

func (a *analyzer) action(fn *function, expr ast.Expr) ref {
	return a.actionAt(fn, expr, 0)
}

func (a *analyzer) actionAt(fn *function, expr ast.Expr, depth int) ref {
	expr = ast.Unparen(expr)
	info := fn.pkg.TypesInfo
	if tv, ok := info.Types[expr]; ok && tv.Value != nil && tv.Value.Kind() == constant.String {
		return constRef(constant.StringVal(tv.Value))
	}
	if call, ok := expr.(*ast.CallExpr); ok {
		if values := a.returnedActions(info, call); len(values) > 0 {
			return constRef(values...)
		}
	}
	if id, ok := expr.(*ast.Ident); ok && depth < 4 {
		obj := info.ObjectOf(id)
		if i := paramIndex(fn, obj); i >= 0 {
			return paramRef(i)
		}
		// A local variable: union of every constant assigned to it.
		var values []string
		for _, rhs := range fn.assigns[obj] {
			r := a.actionAt(fn, rhs, depth+1)
			if len(r.consts) == 0 {
				values = nil
				break
			}
			values = append(values, r.consts...)
		}
		if len(values) > 0 {
			return constRef(dedupe(values)...)
		}
	}
	return unknownRef("action is not a constant at " + a.pos(expr.Pos()))
}

// returnedActions returns the constant actions a called module function can
// return as its first result, for helpers that map a value onto an action.
func (a *analyzer) returnedActions(info *types.Info, call *ast.CallExpr) []string {
	callee, ok := typeutil.Callee(info, call).(*types.Func)
	if !ok {
		return nil
	}
	target := a.funcs[callee.Origin().FullName()]
	if target == nil {
		return nil
	}
	var values []string
	ast.Inspect(target.decl.Body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		ret, ok := n.(*ast.ReturnStmt)
		if !ok || len(ret.Results) == 0 {
			return true
		}
		tv, ok := target.pkg.TypesInfo.Types[ret.Results[0]]
		// The empty action is the zero value returned next to an error.
		if ok && tv.Value != nil && tv.Value.Kind() == constant.String && isAction(tv.Type) &&
			constant.StringVal(tv.Value) != "" {
			values = append(values, constant.StringVal(tv.Value))
		}
		return true
	})
	return dedupe(values)
}

func isAction(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)
	return ok && named.Obj().Name() == "Action" && named.Obj().Pkg() != nil &&
		named.Obj().Pkg().Path() == rbacPkg+"/policy"
}

// resource resolves the RBAC resource type of an object expression, or of a
// resource type string passed to Prepare.
func (a *analyzer) resource(fn *function, expr ast.Expr, depth int) ref {
	expr = ast.Unparen(expr)
	info := fn.pkg.TypesInfo
	where := a.pos(expr.Pos())
	if depth > 8 {
		return unknownRef("object expression too deep at " + where)
	}

	if tv, ok := info.Types[expr]; ok && tv.Value != nil && tv.Value.Kind() == constant.String {
		return constRef(constant.StringVal(tv.Value))
	}
	if names := a.resourceVars(info, expr); len(names) > 0 {
		return constRef(names...)
	}

	switch e := expr.(type) {
	case *ast.CallExpr:
		// x.RBACObject() names the resource of x.
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "RBACObject" {
			return a.resource(fn, sel.X, depth+1)
		}
		if callee, ok := typeutil.Callee(info, e).(*types.Func); ok {
			if name, ok := objectFuncs[callee.Origin().FullName()]; ok {
				return constRef(name)
			}
			if target := a.funcs[callee.Origin().FullName()]; target != nil && returnsObject(callee) {
				if names := a.bodyResources(target); len(names) > 0 {
					return constRef(names...)
				}
			}
		}
	case *ast.SelectorExpr:
		// x.Type is the resource type string of the object x.
		if e.Sel.Name == "Type" {
			if r := a.resource(fn, e.X, depth+1); r.unknown == "" {
				return r
			}
		}
	case *ast.IndexExpr:
		return a.resource(fn, e.X, depth+1)
	case *ast.UnaryExpr:
		return a.resource(fn, e.X, depth+1)
	}

	if tv, ok := info.Types[expr]; ok && tv.Type != nil {
		if r := a.resourceOfType(fn, tv.Type, where); r.unknown == "" {
			return r
		}
	}

	if id, ok := expr.(*ast.Ident); ok {
		obj := info.ObjectOf(id)
		if i := paramIndex(fn, obj); i >= 0 {
			return paramRef(i)
		}
		var values []string
		for _, rhs := range fn.assigns[obj] {
			r := a.resource(fn, rhs, depth+1)
			if len(r.consts) == 0 {
				// A lone symbolic assignment passes through. Among
				// several, one that does not resolve is taken to refine
				// the object (`obj = obj.InOrg(id)`), not to change its
				// type.
				if len(fn.assigns[obj]) == 1 {
					return r
				}
				continue
			}
			values = append(values, r.consts...)
		}
		if len(values) > 0 {
			return constRef(dedupe(values)...)
		}
	}
	return unknownRef("resource of object not determined at " + where)
}

// resourceVars returns the resource types of every rbac.Resource* variable
// mentioned in expr.
func (a *analyzer) resourceVars(info *types.Info, expr ast.Node) []string {
	var names []string
	ast.Inspect(expr, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		v, ok := info.Uses[id].(*types.Var)
		if !ok || v.Pkg() == nil || v.Pkg().Path() != rbacPkg || v.IsField() {
			return true
		}
		if name, ok := a.resources[v.Name()]; ok {
			names = append(names, name)
		}
		return true
	})
	return dedupe(names)
}

// resourceOfType resolves a type that implements rbac.Objecter through the
// rbac.Resource* variables its RBACObject method mentions.
func (a *analyzer) resourceOfType(fn *function, t types.Type, where string) ref {
	for {
		switch u := t.(type) {
		case *types.Pointer:
			t = u.Elem()
			continue
		case *types.Slice:
			t = u.Elem()
			continue
		case *types.Alias:
			t = types.Unalias(t)
			continue
		}
		break
	}
	if tp, ok := t.(*types.TypeParam); ok {
		sig, _ := fn.obj.Type().(*types.Signature)
		if sig != nil {
			for i := 0; i < sig.TypeParams().Len(); i++ {
				if sig.TypeParams().At(i) == tp {
					return typeParamRef(i)
				}
			}
		}
		return unknownRef("type parameter not bound at " + where)
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj().Pkg() == nil {
		return unknownRef("resource of type " + t.String() + " not determined at " + where)
	}
	name := named.Obj().Pkg().Path() + "." + named.Obj().Name()
	if names := a.typeResources(name); len(names) > 0 {
		return constRef(names...)
	}
	return unknownRef("resource of type " + shortName(name) + " not determined at " + where)
}

// objectFuncs lists functions that return an object whose resource cannot be
// read from their body, because the object is carried in a context.
var objectFuncs = map[string]string{
	dbauthzPkg + ".WorkspaceRBACFromContext": "workspace",
}

// returnsObject reports whether fn's first result is an rbac.Object or
// rbac.Objecter.
func returnsObject(fn *types.Func) bool {
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Results().Len() == 0 {
		return false
	}
	named, ok := types.Unalias(sig.Results().At(0).Type()).(*types.Named)
	if !ok || named.Obj().Pkg() == nil || named.Obj().Pkg().Path() != rbacPkg {
		return false
	}
	return named.Obj().Name() == "Object" || named.Obj().Name() == "Objecter"
}

// typeResources returns the resource types named by the RBACObject method of
// the type with the given qualified name.
func (a *analyzer) typeResources(name string) []string {
	if names, ok := a.typeRes[name]; ok {
		return names
	}
	method := a.funcs["("+name+").RBACObject"]
	if method == nil {
		method = a.funcs["(*"+name+").RBACObject"]
	}
	var names []string
	// rbac.Object returns itself, which says nothing about its type.
	if method != nil && name != rbacPkg+".Object" {
		names = a.bodyResources(method)
	}
	a.typeRes[name] = names
	return names
}

// bodyResources returns the resource types an object-returning function can
// produce: the rbac.Resource* variables it mentions, plus those of the
// object-returning functions it calls.
func (a *analyzer) bodyResources(fn *function) []string {
	if names, ok := a.bodyRes[fn.key]; ok {
		return names
	}
	if a.bodyBusy[fn.key] {
		return nil
	}
	a.bodyBusy[fn.key] = true
	defer delete(a.bodyBusy, fn.key)

	info := fn.pkg.TypesInfo
	names := a.resourceVars(info, fn.decl.Body)
	ast.Inspect(fn.decl.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		callee, ok := typeutil.Callee(info, call).(*types.Func)
		if !ok || !returnsObject(callee) {
			return true
		}
		if name, ok := objectFuncs[callee.Origin().FullName()]; ok {
			names = append(names, name)
		}
		if target := a.funcs[callee.Origin().FullName()]; target != nil && target.key != rbacPkg+".Object" {
			names = append(names, a.bodyResources(target)...)
		}
		return true
	})
	names = dedupe(names)
	a.bodyRes[fn.key] = names
	return names
}

func dedupe(values []string) []string {
	if len(values) < 2 {
		return values
	}
	sort.Strings(values)
	out := values[:1]
	for _, v := range values[1:] {
		if v != out[len(out)-1] {
			out = append(out, v)
		}
	}
	return out
}
