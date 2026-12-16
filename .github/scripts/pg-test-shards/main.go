// Command pg-test-shards runs the Go test suite in PostgreSQL CI.
// Go runs packages in parallel, but a few large packages can keep the job
// running long after the rest finish. This command queues slow packages
// first and splits the largest ones into groups of tests called shards.
//
// Most packages run together in one go test invocation. For each sharded
// package, the runner builds one test binary and reuses it across concurrent
// go test invocations, one per shard. Each invocation uses -run or -skip
// with a regular expression to include or exclude tests by name. Go can
// cache each shard's result independently.
//
// For example, the "AV" shard in coderd uses -run=^Test[AV] to run only
// top-level tests whose names start with TestA or TestV. We group initials
// by measured run time so the shards finish at roughly the same time.
// The final shard uses -skip to exclude all initials covered by the other
// shards and run everything else, including examples and fuzz seeds.
// New tests run without changes to the groups.
//
// In enterprise/wsproxy, the runner isolates one test by its full name
// so the two slow proxy tests can run concurrently.
//
// The runner combines JSON events into one stream for gotestsum. It holds
// package pass and skip events until all shards succeed so a later result
// cannot hide a failure in another shard.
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
const defaultShardParallelism = 3

type shardedPackage struct {
	path    string
	filters []string
}

func shardFilters(pkg string) ([]string, error) {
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
	shardParallel := flag.Int("shard-parallel", defaultShardParallelism, "test parallelism within each shard of a sharded package")
	race := flag.Bool("race", false, "enable the race detector")
	flag.Parse()
	if *parallelPackages < 1 || *parallelTests < 1 || *shardParallel < 1 {
		_, _ = fmt.Fprintln(os.Stderr, "parallelism must be positive")
		os.Exit(2)
	}

	patterns := flag.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	args := []string{"test", "-json", "-tags=testsmallbatch", "-v", "-timeout=" + *timeout}
	if *race {
		args = append(args, "-race")
	}
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "count" {
			args = append(args, "-count="+strconv.Itoa(*count))
		}
	})
	if err := runSuite(patterns, args, *parallelPackages, *parallelTests, *shardParallel); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runSuite(patterns, args []string, parallelPackages, parallelTests, shardParallel int) error {
	repo, err := os.Getwd()
	if err != nil {
		return xerrors.Errorf("get repository directory: %w", err)
	}
	//nolint:gosec // The package patterns are positional arguments to go list.
	list := exec.Command("go", append([]string{"list", "-find", "-tags=testsmallbatch", "-f", "{{.Dir}}", "--"}, patterns...)...)
	list.Stderr = os.Stderr
	output, err := list.Output()
	if err != nil {
		return xerrors.Errorf("list test packages: %w", err)
	}
	if len(output) == 0 {
		return xerrors.New("no test packages matched")
	}

	var packages []string
	for _, dir := range strings.Split(strings.TrimRight(string(output), "\r\n"), "\n") {
		pkg, err := filepath.Rel(repo, strings.TrimSuffix(dir, "\r"))
		if err != nil {
			return xerrors.Errorf("resolve package directory %s: %w", dir, err)
		}
		if !filepath.IsLocal(pkg) {
			return xerrors.Errorf("package directory %s is outside the repository", dir)
		}
		packages = append(packages, filepath.ToSlash(pkg))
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
		filters, err := shardFilters(pkg)
		if err != nil {
			return err
		}
		if len(filters) != 0 {
			sharded = append(sharded, shardedPackage{path: "./" + pkg, filters: filters})
		} else {
			whole = append(whole, "./"+pkg)
		}
	}

	runner := testRunner{args: args, shardParallel: shardParallel, output: bufio.NewWriter(os.Stdout)}
	var runs errgroup.Group
	runs.SetLimit(parallelPackages)
	if len(whole) != 0 {
		wholeSlots := max(1, parallelPackages-len(sharded))
		runs.Go(func() error {
			return runner.run(runner.writeLine, append([]string{fmt.Sprintf("-p=%d", wholeSlots), fmt.Sprintf("-parallel=%d", parallelTests)}, whole...)...)
		})
	}
	for _, pkg := range sharded {
		runs.Go(func() error { return runner.runShards(pkg, min(4, parallelPackages)) })
	}
	return errors.Join(runs.Wait(), runner.output.Flush())
}

type testRunner struct {
	args          []string
	shardParallel int
	output        *bufio.Writer
	outputMu      sync.Mutex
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
	if err := r.run(r.writeLine, "-ldflags=-w", fmt.Sprintf("-p=%d", buildSlots), "-c", "-o", binary, pkg.path); err != nil {
		return xerrors.Errorf("build test binary for %s: %w", pkg.path, err)
	}

	// Each shard has its own output path. Go reuses the linked binary
	// when its build ID matches and caches the result for this filter.
	outputs := make([]string, len(pkg.filters))
	for i := range outputs {
		outputs[i] = filepath.Join(dir, fmt.Sprintf("shard-%d.test", i))
		if err := os.Symlink(binaryName, outputs[i]); err != nil {
			return xerrors.Errorf("link test binary for %s: %w", pkg.path, err)
		}
	}
	// A later package pass or skip clears an earlier package failure in the
	// failure report. Emit successful package results only if every shard passed.
	successes := make([][]byte, 0, len(pkg.filters))
	var successesMu sync.Mutex
	var shards errgroup.Group
	for i, filter := range pkg.filters {
		shards.Go(func() error {
			writeLine := func(line []byte) error {
				if isPackageSuccess(line) {
					successesMu.Lock()
					successes = append(successes, line)
					successesMu.Unlock()
					return nil
				}
				return r.writeLine(line)
			}
			return r.run(writeLine, "-ldflags=-w", "-p=1", fmt.Sprintf("-parallel=%d", r.shardParallel), "-o", outputs[i], filter, pkg.path)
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

func (r *testRunner) run(writeLine func([]byte) error, args ...string) error {
	//nolint:gosec // The program and subcommand are fixed, with no shell involved.
	cmd := exec.Command("go", slices.Concat(r.args, args)...)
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
