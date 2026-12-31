// Command complexitycheck fails when changed Go code adds complexity.
//
// It compares each function in the Go files changed since the merge base of
// -base and HEAD, including uncommitted and untracked files, with the same
// function at the merge base. A function fails when a metric is over its limit
// and the function is new or the metric grew. A function that was already
// over a limit passes while that metric does not grow, so existing code only
// has to stop getting worse.
//
// Functions keep their identity when they move between files in the same
// package or when their file moves. Renaming a function makes it new.
// Generated files are skipped.
//
// The metrics are the ones golangci-lint reports: cognitive complexity from
// gocognit and cyclomatic complexity from gocyclo. A //nolint:gocognit or
// //nolint:gocyclo directive in a function's doc comment skips that metric for
// the function.
//
// Usage:
//
//	complexitycheck [-base rev] [-max-cognitive n] [-max-cyclomatic n]
package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/fzipp/gocyclo"
	"github.com/uudashr/gocognit"
	"golang.org/x/xerrors"
)

const hint = `
Split the reported functions into smaller ones. A function already over a
limit passes as long as the metric does not grow.
`

// metric is a per-function measurement with a limit.
type metric struct {
	name string
	// linter is the //nolint name that skips this metric.
	linter  string
	limit   int
	measure func(*ast.FuncDecl) int
}

func newMetrics(maxCognitive, maxCyclomatic int) []metric {
	return []metric{
		{name: "cognitive complexity", linter: "gocognit", limit: maxCognitive, measure: gocognit.Complexity},
		{name: "cyclomatic complexity", linter: "gocyclo", limit: maxCyclomatic, measure: func(fn *ast.FuncDecl) int {
			return gocyclo.Complexity(fn)
		}},
	}
}

// change is a Go file that differs from the merge base.
type change struct {
	// path is relative to the repository root.
	path string
	// basePath is the file's path at the merge base, or empty if the file is
	// new.
	basePath string
}

// sources reads file contents by repository-relative path.
type sources struct {
	head func(path string) ([]byte, error)
	base func(path string) ([]byte, error)
}

// function holds one function's measurements, indexed like the metrics.
type function struct {
	id         string
	line       int
	values     []int
	suppressed []bool
}

type finding struct {
	path   string
	line   int
	fn     string
	metric metric
	value  int
	// base is the value at the merge base, or -1 if the function is new.
	base int
}

func (f finding) String() string {
	if f.base < 0 {
		return fmt.Sprintf("%s:%d: %s of new function %s is %d (limit %d)",
			f.path, f.line, f.metric.name, f.fn, f.value, f.metric.limit)
	}
	return fmt.Sprintf("%s:%d: %s of %s grew from %d to %d (limit %d)",
		f.path, f.line, f.metric.name, f.fn, f.base, f.value, f.metric.limit)
}

func main() {
	baseRev := flag.String("base", "origin/main", "revision whose merge base with HEAD is the comparison point")
	maxCognitive := flag.Int("max-cognitive", 15, "cognitive complexity limit for new or growing functions")
	maxCyclomatic := flag.Int("max-cyclomatic", 20, "cyclomatic complexity limit for new or growing functions")
	flag.Parse()
	os.Exit(run(*baseRev, newMetrics(*maxCognitive, *maxCyclomatic), os.Stderr))
}

// run writes findings to stderr and returns 0 for success, 1 for findings,
// or 2 for errors.
func run(baseRev string, metrics []metric, stderr io.Writer) int {
	findings, err := checkRepo(baseRev, metrics)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "complexitycheck: %v\n", err)
		return 2
	}
	for _, f := range findings {
		_, _ = fmt.Fprintln(stderr, f)
	}
	if len(findings) > 0 {
		_, _ = fmt.Fprint(stderr, hint)
		return 1
	}
	return 0
}

func checkRepo(baseRev string, metrics []metric) ([]finding, error) {
	root, err := gitOutput("", "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	root = strings.TrimSpace(root)
	mergeBase, err := gitOutput(root, "merge-base", baseRev, "HEAD")
	if err != nil {
		return nil, err
	}
	mergeBase = strings.TrimSpace(mergeBase)

	changes, deleted, err := listChanges(root, mergeBase)
	if err != nil {
		return nil, err
	}
	src := sources{
		head: func(p string) ([]byte, error) {
			return os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
		},
		base: func(p string) ([]byte, error) {
			out, err := gitOutput(root, "cat-file", "blob", mergeBase+":"+p)
			return []byte(out), err
		},
	}
	return check(changes, deleted, src, metrics)
}

func gitOutput(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", xerrors.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// listChanges returns the Go files that differ between mergeBase and the
// working tree, and the Go files deleted since mergeBase.
func listChanges(root, mergeBase string) ([]change, []string, error) {
	diff, err := gitOutput(root, "diff", "-z", "--name-status", "--find-renames", mergeBase, "--")
	if err != nil {
		return nil, nil, err
	}
	changes, deleted, err := parseNameStatus(diff)
	if err != nil {
		return nil, nil, err
	}
	untracked, err := gitOutput(root, "ls-files", "-z", "--others", "--exclude-standard", "--", "*.go")
	if err != nil {
		return nil, nil, err
	}
	for _, p := range splitNUL(untracked) {
		changes = append(changes, change{path: p})
	}
	return changes, deleted, nil
}

// parseNameStatus parses `git diff -z --name-status` output, keeping Go files.
func parseNameStatus(out string) ([]change, []string, error) {
	var (
		changes []change
		deleted []string
	)
	fields := splitNUL(out)
	for i := 0; i < len(fields); {
		status := fields[i]
		width := 2
		if strings.HasPrefix(status, "R") || strings.HasPrefix(status, "C") {
			width = 3
		}
		if i+width > len(fields) {
			return nil, nil, xerrors.Errorf("truncated git diff entry %q", status)
		}
		paths := fields[i+1 : i+width]
		i += width

		p := paths[len(paths)-1]
		switch {
		case !strings.HasSuffix(p, ".go"):
		case status == "D":
			deleted = append(deleted, p)
		case status == "A" || strings.HasPrefix(status, "C"):
			changes = append(changes, change{path: p})
		default:
			changes = append(changes, change{path: p, basePath: paths[0]})
		}
	}
	return changes, deleted, nil
}

func splitNUL(s string) []string {
	s = strings.TrimSuffix(s, "\x00")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\x00")
}

// check returns findings for the changed files, sorted by position.
func check(changes []change, deleted []string, src sources, metrics []metric) ([]finding, error) {
	base, err := indexBase(changes, deleted, src.base, metrics)
	if err != nil {
		return nil, err
	}
	var findings []finding
	for _, c := range changes {
		content, err := src.head(c.path)
		if err != nil {
			return nil, xerrors.Errorf("read %s: %w", c.path, err)
		}
		funcs, err := parseFunctions(c.path, content, metrics)
		if err != nil {
			return nil, err
		}
		for _, fn := range funcs {
			findings = append(findings, compare(c, fn, base.lookup(c, fn.id), metrics)...)
		}
	}
	slices.SortFunc(findings, func(a, b finding) int {
		return cmpPosition(a.path, a.line, b.path, b.line)
	})
	return findings, nil
}

func cmpPosition(pathA string, lineA int, pathB string, lineB int) int {
	if c := strings.Compare(pathA, pathB); c != 0 {
		return c
	}
	return lineA - lineB
}

// compare reports each metric of fn that is over its limit and either new or
// higher than in baseValues. A nil baseValues means the function is new.
func compare(c change, fn function, baseValues []int, metrics []metric) []finding {
	var findings []finding
	for i, m := range metrics {
		value := fn.values[i]
		if fn.suppressed[i] || value <= m.limit {
			continue
		}
		baseValue := -1
		if baseValues != nil {
			baseValue = baseValues[i]
		}
		if value > baseValue {
			findings = append(findings, finding{path: c.path, line: fn.line, fn: fn.id, metric: m, value: value, base: baseValue})
		}
	}
	return findings
}

// baseIndex holds merge base measurements for the changed and deleted files.
type baseIndex struct {
	// byFile maps a merge base path to its functions.
	byFile map[string]map[string][]int
	// byDir maps a package directory to the highest values of each function
	// in its changed and deleted files, so functions keep their measurements
	// when they move between files.
	byDir map[string]map[string][]int
}

func indexBase(changes []change, deleted []string, read func(string) ([]byte, error), metrics []metric) (baseIndex, error) {
	idx := baseIndex{byFile: map[string]map[string][]int{}, byDir: map[string]map[string][]int{}}
	add := func(basePath, headPath string) error {
		content, err := read(basePath)
		if err != nil {
			return xerrors.Errorf("read %s at merge base: %w", basePath, err)
		}
		funcs, err := parseFunctions(basePath, content, metrics)
		if err != nil {
			return err
		}
		idx.addFile(basePath, path.Dir(headPath), funcs)
		return nil
	}
	for _, c := range changes {
		if c.basePath == "" {
			continue
		}
		if err := add(c.basePath, c.path); err != nil {
			return baseIndex{}, err
		}
	}
	for _, p := range deleted {
		if err := add(p, p); err != nil {
			return baseIndex{}, err
		}
	}
	return idx, nil
}

func (idx baseIndex) addFile(basePath, dir string, funcs []function) {
	file := map[string][]int{}
	idx.byFile[basePath] = file
	if idx.byDir[dir] == nil {
		idx.byDir[dir] = map[string][]int{}
	}
	pkg := idx.byDir[dir]
	for _, fn := range funcs {
		file[fn.id] = fn.values
		if prev, ok := pkg[fn.id]; ok {
			pkg[fn.id] = maxValues(prev, fn.values)
		} else {
			pkg[fn.id] = fn.values
		}
	}
}

// lookup returns the merge base values of the function id in the changed file
// c, or nil if the function is new.
func (idx baseIndex) lookup(c change, id string) []int {
	if values, ok := idx.byFile[c.basePath][id]; ok && c.basePath != "" {
		return values
	}
	return idx.byDir[path.Dir(c.path)][id]
}

func maxValues(a, b []int) []int {
	out := slices.Clone(a)
	for i := range out {
		out[i] = max(out[i], b[i])
	}
	return out
}

// parseFunctions measures the function declarations in a Go file. It returns
// no functions for generated files.
func parseFunctions(filename string, content []byte, metrics []metric) ([]function, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, content, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		return nil, xerrors.Errorf("parse %s: %w", filename, err)
	}
	if ast.IsGenerated(file) {
		return nil, nil
	}
	var funcs []function
	seen := map[string]int{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		id := funcID(fn)
		// init and blank functions can repeat within a file.
		seen[id]++
		if n := seen[id]; n > 1 {
			id = fmt.Sprintf("%s#%d", id, n)
		}
		funcs = append(funcs, measure(fn, id, fset.Position(fn.Pos()).Line, metrics))
	}
	return funcs, nil
}

func measure(fn *ast.FuncDecl, id string, line int, metrics []metric) function {
	skipped := nolintLinters(fn.Doc)
	f := function{id: id, line: line}
	for _, m := range metrics {
		f.values = append(f.values, m.measure(fn))
		f.suppressed = append(f.suppressed, skipped["all"] || skipped[m.linter])
	}
	return f
}

// funcID names a function by its receiver base type and name. The receiver's
// pointer and type parameters are dropped so they can change without making
// the function new.
func funcID(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	return receiverTypeName(fn.Recv.List[0].Type) + "." + fn.Name.Name
}

func receiverTypeName(expr ast.Expr) string {
	switch t := expr.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return receiverTypeName(t.X)
	case *ast.ParenExpr:
		return receiverTypeName(t.X)
	case *ast.IndexExpr:
		return receiverTypeName(t.X)
	case *ast.IndexListExpr:
		return receiverTypeName(t.X)
	default:
		return "?"
	}
}

// nolintLinters returns the linters named by //nolint directives in a doc
// comment. A directive without a linter list skips all of them.
func nolintLinters(doc *ast.CommentGroup) map[string]bool {
	linters := map[string]bool{}
	if doc == nil {
		return linters
	}
	for _, c := range doc.List {
		text := strings.TrimSpace(strings.TrimPrefix(c.Text, "//"))
		rest, ok := strings.CutPrefix(text, "nolint")
		switch {
		case !ok:
		case rest == "" || rest[0] == ' ':
			linters["all"] = true
		case rest[0] == ':':
			list, _, _ := strings.Cut(rest[1:], " ")
			for _, name := range strings.Split(list, ",") {
				linters[strings.TrimSpace(name)] = true
			}
		}
	}
	return linters
}
