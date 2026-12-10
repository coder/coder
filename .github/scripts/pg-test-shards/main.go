// Run the PG suite, splitting the slowest Go test packages.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sync/errgroup"
	"golang.org/x/xerrors"
)

// Queue slow packages early so they can overlap with the rest of the suite.
var priorityPackages = []string{
	"coderd",
	"enterprise/coderd",
	"cli",
	"enterprise/wsproxy",
	"enterprise",
	"enterprise/coderd/prebuilds",
	"scaletest/createworkspaces",
	"scaletest/reconnectingpty",
	"coderd/database/migrations",
	"coderd/database/pubsub",
	"tailnet",
	"scaletest/workspacebuild",
	"provisioner/terraform",
	"coderd/x/chatd",
	"codersdk/toolsdk",
	"enterprise/cli",
	"support",
	"scaletest/dashboard",
	"enterprise/tailnet",
	"provisionersdk",
}

// The disjoint prefixes balance the estimated cost of top-level tests.
// See https://github.com/coder/coder/pull/33129 for the calculation.
// A final batch always includes the complement, including examples and fuzz seeds.
var shardInitials = map[string][]string{
	"coderd":            {"W", "P", "C", "O", "AV", "TE", "UNFB", "GRL", "MD_"},
	"cli":               {"S", "_BIWN", "CULV", "TRDFH"},
	"enterprise/coderd": {"A", "P_", "GL", "WOD", "UTRMV"},
	"coderd/x/chatd":    {"AQUV", "SOG_IH", "PMDELN"},
}

// Limit concurrency within each shard since all shards of a package run together.
// See https://github.com/coder/coder/pull/33129 for the tuning rationale.
const shardParallelism = 3

type shardedPackage struct {
	path       string
	importPath string
	filters    []string
}

// These disjoint prefixes separate the heaviest uncached integration tests.
var uncachedPrefixes = map[string][]string{
	"cli":               {"Server$", "SSH", "S[actu]", "ExpRpty", "[_BCINW]", "[ULV]", "[TRDFH]"},
	"enterprise/coderd": {"WorkspaceTagsTerraform$", "WorkspaceTemplateParamsChange$", "WorkspaceAuto", "Conn_", "U", "[TRVM]", "P", "G", "A", "[EDLS]"},
}

func shardFilters(pkg string, uncached bool) ([]string, error) {
	if groups := uncachedPrefixes[pkg]; uncached && len(groups) > 0 {
		filters := make([]string, 0, len(groups)+1)
		for _, group := range groups {
			filters = append(filters, "-run=^Test"+group)
		}
		return append(filters, "-skip=^Test("+strings.Join(groups, "|")+")"), nil
	}
	if pkg == "enterprise/wsproxy" {
		// This test and its BlockDirect counterpart each exercise a full proxy.
		const match = "^TestWorkspaceProxyWorkspaceApps$"
		return []string{"-run=" + match, "-skip=" + match}, nil
	}
	groups := shardInitials[pkg]
	if len(groups) == 0 {
		return nil, nil
	}

	filters := make([]string, 0, len(groups)+1)
	seen := make(map[rune]bool)
	for _, group := range groups {
		for _, initial := range group {
			if seen[initial] {
				return nil, xerrors.Errorf("overlapping test groups for %s", pkg)
			}
			seen[initial] = true
		}
		filters = append(filters, "-run=^Test["+group+"]")
	}
	return append(filters, "-skip=^Test["+strings.Join(groups, "")+"]"), nil
}

func main() {
	parallelPackages := flag.Int("p", 8, "package parallelism")
	parallelTests := flag.Int("parallel", 8, "test parallelism for whole packages")
	timeout := flag.String("timeout", "25m", "test timeout")
	count := flag.Int("count", 0, "number of runs for each test (omit to allow caching)")
	flag.Parse()
	if *parallelPackages < 1 || *parallelTests < 1 {
		_, _ = fmt.Fprintln(os.Stderr, "parallelism must be positive")
		os.Exit(2)
	}

	patterns := flag.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	args := []string{"test", "-json", "-tags=testsmallbatch", "-v", "-timeout=" + *timeout}
	var directArgs []string
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "count" {
			args = append(args, "-count="+strconv.Itoa(*count))
			if runtime.GOOS == "linux" {
				directArgs = []string{"-test.v=test2json", "-test.paniconexit0", "-test.timeout=" + *timeout, "-test.count=" + strconv.Itoa(*count)}
			}
		}
	})
	if err := runSuite(patterns, args, directArgs, *parallelPackages, *parallelTests); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runSuite(patterns, args, directArgs []string, parallelPackages, parallelTests int) error {
	repo, err := os.Getwd()
	if err != nil {
		return xerrors.Errorf("get repository directory: %w", err)
	}
	if directArgs != nil {
		// Several Go drivers link concurrently. Limit the GC workers per driver.
		for key, value := range map[string]string{"GOMAXPROCS": strconv.Itoa(min(4, parallelPackages)), "GOGC": "175"} {
			if _, set := os.LookupEnv(key); !set {
				if err := os.Setenv(key, value); err != nil {
					return err
				}
			}
		}
	}
	//nolint:gosec // The package patterns are positional arguments to go list.
	list := exec.Command("go", append([]string{"list", "-find", "-tags=testsmallbatch", "-f", "{{.ImportPath}} {{.Dir}}", "--"}, patterns...)...)
	list.Stderr = os.Stderr
	output, err := list.Output()
	if err != nil {
		return xerrors.Errorf("list test packages: %w", err)
	}
	if len(output) == 0 {
		return xerrors.New("no test packages matched")
	}

	var packages []string
	imports := make(map[string]string)
	for _, line := range strings.Split(strings.TrimRight(string(output), "\r\n"), "\n") {
		importPath, dir, ok := strings.Cut(line, " ")
		if !ok {
			return xerrors.Errorf("invalid package listing %q", line)
		}
		pkg, err := filepath.Rel(repo, strings.TrimSuffix(dir, "\r"))
		if err != nil {
			return xerrors.Errorf("resolve package directory %s: %w", dir, err)
		}
		if !filepath.IsLocal(pkg) {
			return xerrors.Errorf("package directory %s is outside the repository", dir)
		}
		pkg = filepath.ToSlash(pkg)
		packages = append(packages, pkg)
		imports[pkg] = importPath
	}
	priority := make(map[string]int, len(priorityPackages))
	for i, pkg := range priorityPackages {
		// Priorities sort before unlisted packages, which default to zero.
		priority[pkg] = i - len(priorityPackages)
	}
	slices.SortStableFunc(packages, func(a, b string) int { return priority[a] - priority[b] })

	var sharded []shardedPackage
	var whole []string
	for _, pkg := range packages {
		filters, err := shardFilters(pkg, directArgs != nil)
		if err != nil {
			return err
		}
		if len(filters) != 0 {
			sharded = append(sharded, shardedPackage{path: "./" + pkg, importPath: imports[pkg], filters: filters})
		} else {
			whole = append(whole, "./"+pkg)
		}
	}

	runner := testRunner{args: args, output: bufio.NewWriter(os.Stdout), linkFlags: "-ldflags=-w", directArgs: directArgs}
	if directArgs != nil {
		if _, err := exec.LookPath("ld.lld"); err == nil {
			runner.linkFlags += " -extldflags=-fuse-ld=lld"
		}
	}
	var runs errgroup.Group
	runs.SetLimit(parallelPackages)
	if directArgs != nil && len(sharded) > 0 {
		dir, err := os.MkdirTemp(os.Getenv("GOTMPDIR"), "pg-test-tools-")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		runner.converter = filepath.Join(dir, "test2json")
		runner.prepareConverter = sync.OnceValue(func() error {
			// go tool -n may print a temporary path when GOCACHEPROG is active.
			cmd := exec.Command("go", "build", "-o", runner.converter, "cmd/test2json")
			cmd.Stderr = os.Stderr
			if err := cmd.Run(); err != nil {
				return xerrors.Errorf("build test2json: %w", err)
			}
			return nil
		})
		runs.Go(runner.prepareConverter)
	}
	if len(whole) != 0 {
		wholeSlots := max(1, parallelPackages-len(sharded))
		runs.Go(func() error {
			flags := []string{fmt.Sprintf("-p=%d", wholeSlots), fmt.Sprintf("-parallel=%d", parallelTests)}
			if directArgs != nil {
				flags = append(flags, runner.linkFlags)
			}
			return runner.run(runner.writeLine, append(flags, whole...)...)
		})
	}
	for _, pkg := range sharded {
		runs.Go(func() error { return runner.runShards(pkg, min(4, parallelPackages)) })
	}
	return errors.Join(runs.Wait(), runner.output.Flush())
}

type testRunner struct {
	args             []string
	directArgs       []string
	linkFlags        string
	converter        string
	prepareConverter func() error
	output           *bufio.Writer
	outputMu         sync.Mutex
}

func (r *testRunner) runShards(pkg shardedPackage, buildSlots int) error {
	dir, err := os.MkdirTemp(os.Getenv("GOTMPDIR"), "pg-test-shards-")
	if err != nil {
		return xerrors.Errorf("create temporary directory for %s: %w", pkg.path, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	const binaryName = "package.test"
	binary := filepath.Join(dir, binaryName)
	// Match the usual temporary test binary (no DWARF). Up to four build
	// and vet workers let shards start sooner than a single worker.
	if err := r.run(r.writeLine, r.linkFlags, fmt.Sprintf("-p=%d", buildSlots), "-c", "-o", binary, pkg.path); err != nil {
		return xerrors.Errorf("build test binary for %s: %w", pkg.path, err)
	}

	if r.prepareConverter != nil {
		if _, err := os.Stat(binary); errors.Is(err, os.ErrNotExist) {
			// Packages without test files have no binary. Let go report them.
			return r.run(r.writeLine, pkg.path)
		} else if err != nil {
			return err
		}
		if err := r.prepareConverter(); err != nil {
			return err
		}
	}

	// A later package pass or skip clears an earlier package failure in the
	// failure report. Emit successful package results only if every shard passed.
	var successes [][]byte
	var successesMu sync.Mutex
	writeLine := func(line []byte) error {
		if isPackageSuccess(line) {
			successesMu.Lock()
			successes = append(successes, line)
			successesMu.Unlock()
			return nil
		}
		return r.writeLine(line)
	}

	var shards errgroup.Group
	for i, filter := range pkg.filters {
		shards.Go(func() error {
			if r.prepareConverter != nil {
				return r.runBinary(writeLine, pkg, binary, filter)
			}
			// Separate paths let Go reuse the linked binary and cache each filter.
			output := filepath.Join(dir, fmt.Sprintf("shard-%d.test", i))
			if err := os.Symlink(binaryName, output); err != nil {
				return xerrors.Errorf("link test binary for %s: %w", pkg.path, err)
			}
			return r.run(writeLine, "-ldflags=-w", "-p=1", fmt.Sprintf("-parallel=%d", shardParallelism), "-o", output, filter, pkg.path)
		})
	}
	if err := shards.Wait(); err != nil {
		return err
	}
	for _, line := range successes {
		if err := r.writeLine(line); err != nil {
			return xerrors.Errorf("stream package result: %w", err)
		}
	}
	return nil
}

func isPackageSuccess(line []byte) bool {
	// Most lines are test output. Decode only possible pass or skip events.
	if !bytes.Contains(line, []byte(`"Action":"pass"`)) && !bytes.Contains(line, []byte(`"Action":"skip"`)) {
		return false
	}
	var event struct {
		Action  string
		Package string
		Test    string
	}
	return json.Unmarshal(line, &event) == nil && event.Package != "" && event.Test == "" && (event.Action == "pass" || event.Action == "skip")
}

func (r *testRunner) runBinary(writeLine func([]byte) error, pkg shardedPackage, binary, filter string) error {
	parallel := shardParallelism
	if pkg.path == "./cli" && filter == "-run=^TestServer$" {
		// These isolated server cases spend most of their time waiting for I/O.
		parallel = 8
	}
	// test2json ignores SIGINT and SIGQUIT before starting its child.
	args := []string{"-t", "-p", pkg.importPath, "env", "--default-signal=INT,QUIT", binary}
	args = append(args, r.directArgs...)
	args = append(args, fmt.Sprintf("-test.parallel=%d", parallel), "-test."+strings.TrimPrefix(filter, "-"))
	//nolint:gosec // The converter was built with this Go toolchain.
	cmd := exec.Command(r.converter, args...)
	cmd.Dir = pkg.path
	cmd.Env = append(cmd.Environ(), "PATH="+filepath.Join(runtime.GOROOT(), "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	return emit(cmd, writeLine)
}

func (r *testRunner) run(writeLine func([]byte) error, args ...string) error {
	//nolint:gosec // The program and subcommand are fixed, with no shell involved.
	return emit(exec.Command("go", slices.Concat(r.args, args)...), writeLine)
}

func emit(cmd *exec.Cmd, writeLine func([]byte) error) error {
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return xerrors.Errorf("open go test stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return xerrors.Errorf("start go test: %w", err)
	}
	if err := copyOutput(stdout, writeLine); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return xerrors.Errorf("stream go test output: %w", err)
	}
	if err := cmd.Wait(); err != nil {
		return xerrors.Errorf("go test: %w", err)
	}
	return nil
}

func (r *testRunner) writeLine(line []byte) error {
	// Keep each JSON event together for gotestsum.
	r.outputMu.Lock()
	defer r.outputMu.Unlock()
	_, err := r.output.Write(line)
	return err
}

func copyOutput(stdout io.Reader, writeLine func([]byte) error) error {
	reader := bufio.NewReader(stdout)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) != 0 {
			if err := writeLine(line); err != nil {
				return err
			}
		}
		if readErr == io.EOF {
			return nil
		}
		if readErr != nil {
			return readErr
		}
	}
}
